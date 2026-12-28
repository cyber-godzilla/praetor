// Throttled typing smoke test and optional extended diagnostics. Run with PRAETOR_INPUT_PERF=1 and --workers=1.
// Wall-clock timings vary across machines. Check delivery, never gate CI on ms.
import { setTimeout as wait } from "node:timers/promises";
import { test, expect } from "./test";
import { baseInit, largeInventoryLines, makeConfig } from "./fixtures";

test.use({ trace: "off" });

function summary(samples: number[]) {
  const sorted = samples.sort((a, b) => a - b);
  const at = (q: number) => Math.round(sorted[Math.ceil(sorted.length * q) - 1]);
  return { n: sorted.length, median: at(0.5), p95: at(0.95), max: at(1) };
}

// Prefilled scrollback and the number of new lines every 200 ms.
const scenarios = [
  [0, 0], [5000, 0], [5000, 1],
  [5000, 10], [1000, 10], [500, 10],
  [5000, 333], [1000, 333], [50000, 10], [50000, 333],
];

for (const [cap, batchSize] of scenarios) {
  if (process.env.PRAETOR_INPUT_PERF !== "1" && !(cap === 50000 && batchSize === 10)) continue;
  test.describe(`prefill ${cap}, output ${batchSize} lines per batch`, () => {
    const config = makeConfig();
    config.UI.Scrollback = cap || 5000;
    test.use({ init: { ...baseInit, config } });

    test("typing while following output", async ({ page, backend }, testInfo) => {
      test.setTimeout(60000);
      await backend.boot();
      await backend.connect();
      await backend.input.focus();
      const cdp = await page.context().newCDPSession(page);
      await cdp.send("Emulation.setCPUThrottlingRate", { rate: 4 });
      await cdp.send("Performance.enable");
      for (let i = 0; i < cap; i += 500) {
        await backend.text(Array.from({ length: 500 }, (_, j) =>
          `line ${i + j} The guard turns to face you and draws a sword.`));
      }
      await expect(backend.output).toHaveAttribute("data-line-count", String(cap));
      const mounted = await backend.output.locator(".line").count();
      expect(mounted).toBeLessThan(200);
      if (cap) await expect(backend.output.locator(".line").last()).toContainText(`line ${cap - 1} `);
      await cdp.send("HeapProfiler.collectGarbage");
      await wait(400);
      const { metrics } = await cdp.send("Performance.getMetrics");
      const heap = metrics.find(m => m.name === "JSHeapUsedSize")!.value;
      const lines = batchSize === 333 ? largeInventoryLines() :
        Array.from({ length: batchSize }, (_, i) => `The guard turns to face you and draws a sword. ${i}`);
      // Cross the 256-row trim threshold in both normal traffic and bursts.
      const batches = batchSize === 333 ? 10 : 27;

      // Schedule output in the page and key events in Node. Awaiting each
      // previous key or batch before dispatching the next hides stalls.
      const probe = await backend.input.evaluateHandle((input, { lines, batches }) => {
        const events = lines.map(text => ({
          kind: "text", text: { text, segments: [{ text }], timestamp: 0 },
        }));
        const inputs: number[] = [];
        const frames: number[] = [];
        input.addEventListener("input", () => {
          inputs.push(performance.now());
          requestAnimationFrame(() => frames.push(performance.now()));
        });
        const outputDone = new Promise<void>(resolve => {
          if (!events.length) return resolve();
          let sent = 0;
          const timer = setInterval(() => {
            window.__praetorFake!.emit("praetor:events", structuredClone(events));
            if (++sent === batches) {
              clearInterval(timer);
              resolve();
            }
          }, 200);
        });
        return { inputs, frames, outputDone, origin: performance.timeOrigin };
      }, { lines, batches });

      // Walk across the 200 ms output cycle instead of always hitting the same phase.
      const dispatch: number[] = [];
      await Promise.all(Array.from({ length: Math.floor(batches * 200 / 113) }, async (_, i) => {
        await wait(i * 113 + 10);
        dispatch.push(Date.now());
        await cdp.send("Input.dispatchKeyEvent", { type: "keyDown", key: "a", code: "KeyA", text: "a" });
        await cdp.send("Input.dispatchKeyEvent", { type: "keyUp", key: "a", code: "KeyA" });
      }));
      const result = await probe.evaluate(async ({ inputs, frames, outputDone, origin }) => {
        await outputDone;
        await new Promise(requestAnimationFrame);
        return { inputs, frames, origin };
      });
      expect(result.inputs).toHaveLength(dispatch.length);
      await expect(backend.input).toHaveValue("a".repeat(dispatch.length));
      expect(result.frames).toHaveLength(dispatch.length);
      const elapsed = (times: number[]) => times.map((t, i) => result.origin + t - dispatch[i]);
      if (cap) {
        await expect(backend.output).toHaveAttribute("data-line-count", String(cap + (batchSize * batches) % 257));
      }
      expect(await backend.output.locator(".line").count()).toBeLessThan(200);
      expect(await backend.output.evaluate(el => el.scrollHeight - el.scrollTop - el.clientHeight)).toBeLessThanOrEqual(2);
      const report = {
        cap, batchSize, mounted, heapMiB: Math.round(heap / 1048576),
        toInputMs: summary(elapsed(result.inputs)), toFrameMs: summary(elapsed(result.frames)),
      };
      await testInfo.attach("input-latency.json", {
        body: JSON.stringify(report, null, 2), contentType: "application/json",
      });
      console.log(report);
    });
  });
}
