import { test, expect } from "./test";
import { baseInit, largeInventoryLines, lines, makeConfig, styled } from "./fixtures";

const trimmedConfig = makeConfig();
trimmedConfig.UI.Scrollback = 1000;

test("game text renders with its segment styles", async ({ backend }) => {
  await backend.boot();
  await backend.connect();
  await backend.text(["You are standing in the forum.", styled]);
  await expect(backend.output).toContainText("You are standing in the forum.");
  await expect(backend.output.locator("span", { hasText: "bold" })).toHaveCSS("font-weight", "700");
  await expect(backend.output.locator("span", { hasText: "italic" })).toHaveCSS("font-style", "italic");
  await expect(backend.output.locator("span", { hasText: "red" })).toHaveCSS("color", "rgb(255, 0, 0)");
});

test("All keeps searchable history across game logins", async ({ page, backend }) => {
  await backend.boot();
  await backend.connect();
  await backend.text(["before switching characters", ...lines(1000)]);
  await backend.events([{ kind: "conn", conn: { state: "disconnected" } }]);
  await expect(backend.output).toHaveCount(0);
  await backend.connect();
  await backend.text(["after switching characters"]);
  await expect(backend.output.getByText("after switching characters")).toBeInViewport();
  await backend.input.press("Control+f");
  await page.getByPlaceholder("Find in scrollback…").fill("before switching characters");
  await expect(backend.output.locator(".line.search-current")).toBeInViewport();
});

test("a 2000-line burst leaves the pane at the tail", async ({ backend }) => {
  await backend.boot();
  await backend.connect();
  await backend.text(lines(2000));
  await expect(backend.output.getByText("line 2000")).toBeVisible();
  // Distance from the bottom, in px; the follow logic must keep it at ~0.
  await expect
    .poll(() => backend.output.evaluate((el) => el.scrollHeight - el.scrollTop - el.clientHeight))
    .toBeLessThanOrEqual(2);
  // Sanity: the pane really is scrollable, so the assertion above means something.
  expect(await backend.output.evaluate((el) => el.scrollHeight > el.clientHeight)).toBe(true);
});

test("successive chunks of wrapped text stay pinned to the tail", async ({ backend }) => {
  await backend.boot();
  await backend.connect();

  const wrappedLines = (start: number, count: number) =>
    Array.from(
      { length: count },
      (_, i) => `wrapped ${start + i}: ${"content that must wrap across several visual rows ".repeat(8)}`,
    );

  await backend.text(wrappedLines(1, 300));
  for (let start = 301; start <= 401; start += 25) {
    await backend.text(wrappedLines(start, 25));
  }

  await expect(backend.output.getByText("wrapped 425:", { exact: false })).toBeVisible();
  await expect
    .poll(() => backend.output.evaluate((el) => el.scrollHeight - el.scrollTop - el.clientHeight))
    .toBeLessThanOrEqual(2);
});

test.describe("when a large block crosses the scrollback trim threshold", () => {
  test.use({ init: { ...baseInit, config: trimmedConfig } });

  test("a 333-line inventory containing gold tiaras stays at the tail", async ({ backend, page }) => {
    await backend.boot();
    await backend.connect();
    await backend.text(lines(1000));
    await expect
      .poll(() => backend.output.evaluate((el) => el.scrollHeight - el.scrollTop - el.clientHeight))
      .toBeLessThanOrEqual(2);

    const inventory = largeInventoryLines();
    expect(inventory).toHaveLength(333);
    await backend.text(inventory);

    await expect(backend.output.getByText("End of inventory.")).toBeVisible();
    await expect
      .poll(() => backend.output.evaluate((el) => el.scrollHeight - el.scrollTop - el.clientHeight))
      .toBeLessThanOrEqual(2);

    // Search all retained text, including inventory rows above the mounted window.
    await backend.input.press("Control+f");
    const search = page.getByPlaceholder("Find in scrollback…");
    await search.fill("a gold tiara");
    await expect(page.locator(".searchbar .count")).toHaveText("111/111");
    await expect(backend.output.locator(".line.search-current")).toBeInViewport();
  });

  test("the same trim does not yank a deliberately detached viewport to the tail", async ({ backend }) => {
    await backend.boot();
    await backend.connect();
    await backend.text(lines(1000));
    await expect
      .poll(() => backend.output.evaluate((el) => el.scrollHeight - el.scrollTop - el.clientHeight))
      .toBeLessThanOrEqual(2);

    await backend.output.evaluate((el) => {
      el.scrollTop = 0;
      el.dispatchEvent(new Event("scroll"));
    });
    await backend.text(largeInventoryLines());
    await expect(backend.output).toHaveAttribute("data-line-count", "1076");
    await expect(backend.output.getByText("line 0258", { exact: true })).toBeInViewport();
    expect(
      await backend.output.evaluate((el) => el.scrollHeight - el.scrollTop - el.clientHeight),
    ).toBeGreaterThan(1000);
  });
});

test("search, paging and Home/End mount older rows without losing the live tail", async ({ page, backend }) => {
  await backend.boot();
  await backend.connect();
  const history = lines(5000);
  history[1200] = "old marker " + "a long wrapped description ".repeat(20);
  history[3700] = "new marker";
  await backend.text(history);
  await expect(backend.output.getByText("line 5000")).toBeInViewport();
  await expect(backend.output.getByText("new marker")).toHaveCount(0);

  await backend.input.press("Control+f");
  const query = page.getByPlaceholder("Find in scrollback…");
  await query.fill("marker");
  const match = backend.output.locator(".line.search-current");
  await expect(match).toHaveText("new marker");
  await expect(match).toBeInViewport();
  await query.press("Enter");
  await expect(match).toContainText("old marker");
  await expect(match).toBeInViewport();
  await query.press("Escape");
  await page.keyboard.press("Home");
  await expect(backend.output.getByText("line 0001", { exact: true })).toBeInViewport();
  await page.keyboard.press("PageDown");
  await expect(backend.output.getByText("line 0001", { exact: true })).not.toBeInViewport();
  await page.keyboard.press("End");
  await expect(backend.output.getByText("line 5000")).toBeInViewport();
  await backend.text(["new tail"]);
  await expect(backend.output.getByText("new tail")).toBeInViewport();
});

test("selection and Copy span unmounted rows and release them on collapse", async ({ page, backend }) => {
  await backend.boot();
  await backend.connect();
  await backend.text(lines(2500));
  await backend.input.press("Home");
  const first = backend.output.getByText("line 0001", { exact: true });
  await expect(first).toBeInViewport();
  await first.evaluate(el => {
    const text = el.firstChild!;
    window.getSelection()!.setBaseAndExtent(text, 0, text, 4);
  });
  await expect.poll(() => page.evaluate(() => window.getSelection()?.toString())).toBe("line");
  await backend.output.evaluate(el => { el.scrollTop = el.scrollHeight * 0.12; });
  await expect(backend.output.locator('[data-row="300"]')).toBeInViewport();
  await expect(first).toHaveCount(1);
  expect(await backend.output.locator(".line").count()).toBeLessThan(200);
  await backend.output.locator('[data-row="300"]').evaluate(el => {
    const text = el.querySelector("span")!.firstChild!;
    const selection = window.getSelection()!;
    selection.extend(text, text.textContent!.length);
  });
  await expect.poll(() => page.evaluate(() => window.getSelection()?.toString().trim().split(/\n+/))).toEqual(lines(301));
  const copied = await page.evaluate(() => window.getSelection()!.toString());
  await backend.output.dispatchEvent("contextmenu");
  await page.getByRole("menuitem", { name: "Copy", exact: true }).click();
  await expect.poll(() => backend.args("ClipboardSet")).toEqual([[copied]]);
  await page.evaluate(() => window.getSelection()!.removeAllRanges());
  await expect(first).toHaveCount(0);
});

test.describe("reading wrapped history", () => {
  test.use({ init: { ...baseInit, config: trimmedConfig } });

  test("a retained row stays at the same pixel through a trim and resize", async ({ page, backend }) => {
    await backend.boot();
    await backend.connect();
    await backend.text(lines(1000).map(line => line + " long wrapped output".repeat(12)));
    await backend.input.press("Control+f");
    const query = page.getByPlaceholder("Find in scrollback…");
    await query.fill("line 0510");
    const target = backend.output.locator(".line.search-current");
    await expect(target).toBeInViewport();
    const topRow = () => backend.output.evaluate(el => {
      const bounds = el.getBoundingClientRect();
      const row = document.elementFromPoint(bounds.left + 35, bounds.top + 10)?.closest("[data-row]");
      if (!row) return null;
      return { index: row.getAttribute("data-row"), y: Math.round(row.getBoundingClientRect().top - bounds.top) };
    });
    await expect.poll(topRow).not.toBeNull();
    const before = await topRow();
    await backend.text(largeInventoryLines());
    await expect(backend.output).toHaveAttribute("data-line-count", "1076");
    await expect.poll(topRow).toEqual(before);
    await page.setViewportSize({ width: 1050, height: 790 });
    await expect.poll(async () => (await topRow())?.index).toBe(before?.index);
  });
});
