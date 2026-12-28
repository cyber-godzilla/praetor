import { test, expect } from "./test";
import type { Locator } from "@playwright/test";
import { baseInit, makeConfig } from "./fixtures";

async function bounds(locator: Locator) {
  const result = await locator.boundingBox();
  if (!result) throw new Error("expected visible element to have a bounding box");
  return result;
}

test.beforeEach(async ({ backend }) => {
  await backend.boot();
  await backend.connect();
});

test("spellcheck setting reaches the command input", async ({ backend }) => {
  await expect(backend.input).toHaveAttribute("spellcheck", "false");
});

test("Enter sends the typed command and clears the input", async ({ page, backend }) => {
  await backend.input.click();
  await page.keyboard.type("look");
  await page.keyboard.press("Enter");
  await expect.poll(() => backend.args("SendInput")).toEqual([["look"]]);
  await expect(backend.input).toHaveValue("");
});

for (const keep of [false, true]) {
  test.describe(`type ahead with KeepInputOnSend=${keep}`, () => {
    const config = makeConfig();
    config.UI.KeepInputOnSend = keep;
    test.use({ init: { ...baseInit, config } });

    test("a pending send and its status check preserve the next draft", async ({ page, backend }) => {
      // Hold the bridge promises independently so input lands inside both waits.
      const gate = await page.evaluateHandle(() => {
        const gui = window.go!.gui!;
        const app = gui.GuiApp!;
        let finishSend!: () => void;
        let finishStatus!: () => void;
        const send = new Promise<void>(resolve => { finishSend = resolve; });
        const status = new Promise<void>(resolve => { finishStatus = resolve; });
        let sent = false;
        let checking = false;
        gui.GuiApp = new Proxy(app, {
          get(target, method: string) {
            if (method === "SendInput") {
              return async (line: string) => {
                await target.SendInput(line);
                await send;
                sent = true;
              };
            }
            if (method === "InputChainStatus" && sent) {
              return async () => {
                checking = true;
                await status;
                return target.InputChainStatus();
              };
            }
            return target[method];
          },
        });
        return { finishSend, finishStatus, checking: () => checking };
      });
      await backend.input.fill("look");
      await page.keyboard.press("Enter");
      await expect.poll(() => backend.args("SendInput")).toEqual([["look"]]);
      await expect(backend.input).toBeFocused();
      await page.keyboard.type("no");
      await expect(backend.input).toHaveValue("no");
      await gate.evaluate(g => g.finishSend());
      await expect.poll(() => gate.evaluate(g => g.checking())).toBe(true);
      await page.keyboard.type("rth");
      await expect(backend.input).toHaveValue("north");
      await page.keyboard.press("Enter");
      await expect.poll(() => backend.args("SendInput")).toEqual([["look"], ["north"]]);
      await page.keyboard.type("east");
      await gate.evaluate(g => g.finishStatus());
      await expect(backend.input).toHaveValue("east");
      await expect(backend.input).toBeFocused();
    });
  });
}

test("typed mode arguments reach the shared command parser unchanged", async ({ page, backend }) => {
  await backend.input.fill("/mode unlock_all sack");
  await page.keyboard.press("Enter");
  await backend.input.fill('/mode unlock_all from:"2 sack"');
  await page.keyboard.press("Enter");

  await expect.poll(() => backend.args("SendInput")).toEqual([
    ["/mode unlock_all sack"],
    ['/mode unlock_all from:"2 sack"'],
  ]);
  expect(await backend.args("SetMode")).toEqual([]);
});

test.describe("retain input after send", () => {
  const retainConfig = makeConfig();
  retainConfig.UI.KeepInputOnSend = true;
  test.use({ init: { ...baseInit, config: retainConfig } });

  test("retains game commands but clears every slash command", async ({ page, backend }) => {
    await backend.input.fill("look");
    await page.keyboard.press("Enter");
    await expect(backend.input).toHaveValue("look");

    await backend.input.fill("/sm hunt");
    await page.keyboard.press("Enter");
    await expect(backend.input).toHaveValue("");
    await expect(page.getByTestId("e2e-hint")).toHaveCount(0);

    await backend.input.fill("/mode hunt_wolves");
    await page.keyboard.press("Enter");
    await expect(backend.input).toHaveValue("");

    // Unknown slash commands still route through SendInput, and must follow
    // the same clearing rule without needing their own special case here.
    await backend.input.fill("/future-command argument");
    await page.keyboard.press("Enter");
    await expect(backend.input).toHaveValue("");

    await backend.input.fill("  /another-future-command");
    await page.keyboard.press("Enter");
    await expect(backend.input).toHaveValue("");

    await expect.poll(() => backend.args("SendInput")).toEqual([
      ["look"],
      ["/sm hunt"],
      ["/mode hunt_wolves"],
      ["/future-command argument"],
      ["  /another-future-command"],
    ]);
  });
});

test("the Automation Bar gives PraetorScript the full space left of its controls", async ({ page, backend }) => {
  const controls = page.getByTestId("input-controls");
  const placeholder = page.getByTestId("chain-status-placeholder");
  const play = page.getByRole("button", { name: /play/i });
  const mode = page.getByTitle("Switch mode");

  await expect(placeholder).toHaveText("PraetorScript idle");
  await expect(play).toBeVisible();
  await expect(mode).toBeVisible();
  await expect(page.getByRole("button", { name: "Stop command chain" })).toHaveCount(0);

  const inputBox = await bounds(backend.input);
  const controlsBox = await bounds(controls);
  const placeholderBox = await bounds(placeholder);
  const playBox = await bounds(play);
  const idleModeBox = await bounds(mode);
  expect(controlsBox.y).toBeGreaterThanOrEqual(inputBox.y + inputBox.height - 1);
  expect(placeholderBox.x).toBeCloseTo(controlsBox.x + 12, 0);
  expect(placeholderBox.x + placeholderBox.width).toBeCloseTo(playBox.x - 8, 0);

  await backend.input.fill("stand&&look");
  await page.keyboard.press("Enter");

  const stop = page.getByRole("button", { name: "Stop command chain" });
  await expect(stop).toBeVisible();
  await expect(placeholder).toHaveCount(0);
  await expect(page.getByTestId("chain-status")).toContainText("2/2");
  await expect(page.getByTestId("chain-status")).toContainText("waiting for unbusy");
  await expect(play).toHaveCount(0);

  const activeStatusBox = await bounds(page.getByTestId("chain-status"));
  const stopBox = await bounds(stop);
  const activeModeBox = await bounds(mode);
  expect(activeStatusBox.x).toBeCloseTo(controlsBox.x + 12, 0);
  expect(activeStatusBox.x + activeStatusBox.width).toBeCloseTo(stopBox.x - 8, 0);
  expect(activeModeBox.x).toBeCloseTo(idleModeBox.x, 0);

  await stop.click();
  await expect.poll(() => backend.args("AbortInputChains")).toEqual([[]]);
  await expect(stop).toHaveCount(0);
  await expect(play).toBeVisible();
  await expect(placeholder).toHaveText("PraetorScript idle");
});

test("the Automation Bar stays below both one-line and five-line input", async ({ page, backend }) => {
  const controls = page.getByTestId("input-controls");
  const mode = page.getByTitle("Switch mode");
  const oneLineInput = await bounds(backend.input);
  const oneLineControls = await bounds(controls);
  const oneLineMode = await bounds(mode);
  expect(oneLineControls.y).toBeGreaterThanOrEqual(oneLineInput.y + oneLineInput.height - 1);

  await backend.input.fill("one\ntwo\nthree\nfour\nfive");
  await expect(backend.input).toHaveValue("one\ntwo\nthree\nfour\nfive");

  const fiveLineInput = await bounds(backend.input);
  const fiveLineControls = await bounds(controls);
  const fiveLineMode = await bounds(mode);
  expect(fiveLineInput.height).toBeGreaterThan(oneLineInput.height + 40);
  expect(fiveLineControls.y).toBeGreaterThanOrEqual(fiveLineInput.y + fiveLineInput.height - 1);
  expect(fiveLineMode.x).toBeCloseTo(oneLineMode.x, 0);
  await expect(page.getByTestId("chain-status-placeholder")).toHaveText("PraetorScript idle");
});

test("a standalone PraetorScript control exposes the chain stop control", async ({ page, backend }) => {
  await backend.input.fill("$(wait-for \"ready\" timeout 30)");
  await page.keyboard.press("Enter");

  const stop = page.getByRole("button", { name: "Stop command chain" });
  await expect(stop).toBeVisible();
  await expect(page.getByTestId("chain-status")).toContainText("waiting for “ready”");
  await expect(page.getByTestId("chain-status")).toContainText("30s");
  await expect.poll(() => backend.args("SendInput")).toEqual([["$(wait-for \"ready\" timeout 30)"]]);

  await stop.click();
  await expect.poll(() => backend.args("AbortInputChains")).toEqual([[]]);
});

test("paced chains show their fixed starting delay", async ({ page, backend }) => {
  await backend.input.fill("look;;inventory");
  await page.keyboard.press("Enter");

  const status = page.getByTestId("chain-status");
  await expect(status).toContainText("2/2");
  await expect(status).toContainText("pacing");
  await expect(status).toContainText("0.9s");
});

test("/guide opens the welcome wiki links without navigating automatically", async ({ page, backend }) => {
  await backend.input.click();
  await page.keyboard.type("/guide");
  await page.keyboard.press("Enter");

  await expect(page.getByText("Welcome to Praetor", { exact: true })).toBeVisible();
  const settings = page.getByRole("navigation", { name: "Praetor settings" });
  await expect(settings).toBeVisible();
  await expect(settings.locator("button.active")).toHaveText("Application");
  expect(await backend.args("OpenURL")).toEqual([]);
});

test("slash-command editors open within their owning settings section", async ({ page, backend }) => {
  async function submit(command: string) {
    await backend.input.fill(command);
    await page.keyboard.press("Enter");
  }

  async function expectSection(dialogName: string, section: string) {
    const dialog = page.getByRole("dialog", { name: dialogName, exact: true });
    await expect(dialog).toBeVisible();
    const settings = dialog.getByRole("navigation", { name: "Praetor settings" });
    await expect(settings).toBeVisible();
    await expect(settings.locator("button.active")).toHaveText(section);
    await dialog.getByLabel("Close").click();
  }

  await submit("/help");
  await expectSection("Help", "Tools & help");

  await submit("/guide");
  await expectSection("Welcome to Praetor", "Application");

  await submit("/list");
  await expectSection("Switch Mode", "Automation");

  await submit("/kudos");
  await expectSection("Kudos", "Tools & help");

  await submit("/notes");
  await expectSection("Notes", "Tools & help");

  await submit("/character");
  const characterMenu = page.getByRole("dialog", { name: "Praetor / Character", exact: true });
  await expect(characterMenu).toBeVisible();
  await expect(characterMenu.getByRole("navigation", { name: "Praetor settings" }).locator("button.active"))
    .toHaveText("Character");
  await expect(page.getByRole("menu", { name: "Choose character profile" })).toHaveCount(0);
  await characterMenu.getByLabel("Close").click();

  for (const route of ["wiki", "maps", "calc"]) {
    await backend.events([{ kind: "openMenu", openMenu: route }]);
    const title = route === "wiki" ? "Wiki bookmarks" : route === "maps" ? "Map bookmarks" : "Rank-Bonus Calculator";
    await expectSection(title, "Tools & help");
  }
});

test("Shift+Enter inserts a newline; Enter sends the block as one message", async ({ page, backend }) => {
  await backend.input.click();
  await page.keyboard.type("say hello");
  await page.keyboard.press("Shift+Enter");
  await page.keyboard.type("there");
  await expect(backend.input).toHaveValue("say hello\nthere");
  await page.keyboard.press("Enter");
  await expect.poll(() => backend.args("SendInput")).toEqual([["say hello\nthere"]]);
});

test("Ctrl+R filters history and Enter sends the match", async ({ page, backend }) => {
  await backend.input.click();
  await page.keyboard.type("look");
  await page.keyboard.press("Enter");
  await page.keyboard.type("get sword");
  await page.keyboard.press("Enter");
  await expect.poll(() => backend.args("SendInput")).toEqual([["look"], ["get sword"]]);

  await page.keyboard.press("Control+r");
  await expect(page.locator(".rsearch")).toBeVisible();
  await page.keyboard.type("lo");
  await expect(page.locator(".rsearch")).toContainText("lo");
  await expect(backend.input).toHaveValue("look");
  await page.keyboard.press("Enter");
  await expect.poll(() => backend.args("SendInput")).toEqual([["look"], ["get sword"], ["look"]]);
  await expect(page.locator(".rsearch")).toHaveCount(0);
});

test("/mode hint lists the loaded modes and Tab completes a unique prefix", async ({ page, backend }) => {
  const hint = page.getByTestId("e2e-hint");
  await backend.input.click();
  await page.keyboard.type("/mode ");
  await expect(hint).toBeVisible();
  await expect(hint).toContainText("hunt");
  await expect(hint).toContainText("hunt_wolves");
  await expect(hint).toContainText("disable");
  await page.keyboard.type("hunt_w");
  await expect(hint).not.toContainText("disable");
  await page.keyboard.press("Tab");
  await expect(backend.input).toHaveValue(/^\/mode hunt_wolves/);
  // completion never sends. This is a synchronous read, not expect.poll: a
  // poll's first sample would pass trivially even if completion secretly
  // queued a send, because the preceding `toHaveValue` round trip already
  // flushed the microtask chain a stray send would ride — polling again
  // afterward proves nothing a synchronous check doesn't already prove.
  expect(await backend.args("SendInput")).toEqual([]);
});
