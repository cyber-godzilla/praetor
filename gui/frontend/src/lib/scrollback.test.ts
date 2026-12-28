import { expect, it } from "vitest";
import { Scrollback } from "./scrollback.svelte";
import { RowHeights } from "./row-heights";

it("preserves chronological ranges and filtered IDs over wraps and cap changes", () => {
  const lines = new Scrollback();
  const expected: number[] = [];
  let id = 0;
  for (const cap of [100, 500, 50, 0, 1000]) {
    for (let i = 0; i < 1800; i++) {
      id += 3;
      lines.append({ id, segments: [], isEcho: false }, cap);
      expected.push(id);
      if (cap && expected.length > cap + 256) expected.splice(0, expected.length - cap);
    }
    expect(lines.length).toBe(expected.length);
    expect(lines.range().map(row => row.id)).toEqual(expected);
    expect(lines.range(lines.first + 3, lines.first + 7).map(row => row.id)).toEqual(expected.slice(3, 7));
    expect(lines.indexOfID(expected[3])).toBe(lines.first + 3);
    expect(lines.indexOfID(expected[3] - 1)).toBe(-1);
    expect(lines.indexOfID(id + 1)).toBe(-1);
    expect(lines.at(0)?.id).toBe(expected[0]);
    expect(lines.at(-1)?.id).toBe(id);
    expect(lines.at(lines.length)).toBeUndefined();
  }
});

it("keeps wrapped-row offsets consistent through measurement, reflow and eviction", () => {
  const heights = new RowHeights(20);
  for (let i = 0; i < 1024; i += 3) heights.measure(i, 60);
  expect(heights.measure(300, 60)).toBe(false);
  heights.measure(300, 20);
  heights.measure(303, 90);
  const first = 257;
  heights.discardBefore(first);
  let y = 0;
  for (let i = first; i < 1024; i++) {
    expect(heights.height(first, i)).toBe(y);
    expect(heights.locate(first, 1024, y + 5)).toEqual({ index: i, offset: 5 });
    y += i === 303 ? 90 : i % 3 === 0 && i !== 300 ? 60 : 20;
  }
  expect(heights.locate(first, 1024, y)).toEqual({ index: 1024, offset: 0 });
  expect(heights.height(0, first)).toBe(first * 20);
});
