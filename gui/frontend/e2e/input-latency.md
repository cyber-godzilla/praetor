# Command input latency under live output

The GUI retains the configured history per tab in a circular buffer. It mounts
the current viewport and nearby rows, with extra rows pinned for native text
selection. Ctrl+F searches the full retained history. The default is 5,000 lines.
For a longer history, set `ui.scrollback` to `50000` in
[configuration](../../../docs/configuration.md). Text and styling still use
memory for each retained line.

## Slow-machine regression test

The regular Chromium suite runs the 50,000-line typing case at 4× CPU slowdown.
It fills the buffer, emits ten rows every 200 ms through the first trim, and
checks every character, the retained count, the mounted row count and the gap
to the live tail. Each run attaches `input-latency.json` to the Playwright
report. Wall-clock latency is diagnostic because shared CI workers vary.

Run from `gui/frontend` with Playwright Chromium installed. Use one worker
and stop any preview on port 4321 so the build is fresh. The first command
runs the smoke case and the second runs all ten scenarios.

```sh
npx playwright test e2e/input-latency.spec.ts --workers=1 --reporter=list
PRAETOR_INPUT_PERF=1 npx playwright test e2e/input-latency.spec.ts --workers=1 --reporter=list
```

## Windowed output results

The 1280 × 800 pane mounted 64 rows at the tail in each prefilled case.
Both the 10- and 333-line batches cross the trim threshold. Continuous typing delivered all
47 characters in ordinary runs and all 17 in burst runs. In this small burst
sample the 95th percentile is the slowest key.

| Retained lines | New lines every 200 ms | JS heap MiB | Median to input (ms) | p95 to input (ms) | p95 to frame callback (ms) |
| ---: | ---: | ---: | ---: | ---: | ---: |
| 5,000 | 0 | 5 | 5 | 7 | 9 |
| 5,000 | 1 | 5 | 6 | 7 | 18 |
| 5,000 | 10 | 5 | 5 | 9 | 19 |
| 50,000 | 10 | 15 | 5 | 6 | 16 |
| 5,000 | 333 | 5 | 5 | 20 | 22 |
| 50,000 | 333 | 15 | 5 | 20 | 23 |

At 50 lines/s two additional 50,000-line runs reached 10 ms p95. Repeat runs before
drawing conclusions from small differences. The single-digit target remains
a stretch during repeated inventory bursts. After changing output or input,
compare the long-session test to the 5,000-line cases and verify native
scrolling, wrapping, search jumps and selection on a low-end Mac when available.

## Original baseline and methodology

Baseline production build at `8f8be92`, fake Wails bridge, 1280 × 800 headless Chromium
on Linux, 4× renderer CPU throttling. The runner and browser shared two physical
cores (four hardware threads) on a Ryzen AI 9 HX 370. This approximates a slow
CPU. A 4 GB machine under memory pressure and the Mac's WKWebView still need
hardware validation. The heap figure measures live JavaScript after garbage collection before
typing. DOM storage, native allocations, GPU memory and the Go process are extra.

The driver types a character every 113 ms as the pane follows the tail. Each
batch arrives on a 200 ms timer. Times start at key dispatch in Node and include
automation overhead. The input event measures when the browser delivers the edit. The
next animation callback runs before painting, so visible latency can be higher.
Use a provisional goal of **under 10 ms p95 to input** during ordinary output.
At 60 Hz one refresh takes 16.7 ms.

| Prefilled lines | Lines per batch | JS heap MiB | Median to input (ms) | p95 to input (ms) | p95 to frame callback (ms) |
| ---: | ---: | ---: | ---: | ---: | ---: |
| 0 | 0 | 3 | 6 | 7 | 9 |
| 5,000 | 0 | 46 | 6 | 7 | 15 |
| 5,000 | 1 | 46 | 23 | 53 | 61 |
| 5,000 | 10 | 46 | 19 | 71 | 81 |
| 1,000 | 10 | 12 | 7 | 15 | 20 |
| 500 | 10 | 8 | 5 | 11 | 18 |
| 5,000 | 333 | 46 | 49 | 172 | 190 |
| 1,000 | 333 | 12 | 7 | 73 | 78 |

Each ordinary run sampled 40 keys. The stress runs replayed ten 333-line
inventories and sampled 17 keys, so their p95 is the maximum. Timings vary
between runs. At 500 lines and 50 lines/s, two runs measured 9 and 11 ms p95.
Every scheduled character arrived in the typing runs.

## What caused the spikes

The original output pane kept a keyed Svelte loop over every retained row.
Each append revisited the list even when no history expired. The 5,000-line
baseline measured 53 ms at p95 when adding one row per batch. Only 23 rows
arrived in that case, well below the first trim. Skipping offscreen paint
with `content-visibility: auto` still left the entire list mounted.

The other spike came from shifting every surviving slot in a reactive array
on a front trim. An isolated probe prefilled the buffer, added 256 rows, then
timed the next append. With rendering limited to 100 rows, synchronous event
delivery including that trim took 17 ms at 5,000 lines and 73 ms at 20,000.
Removing the output loop entirely still cost 84 ms at 20,000. These phase
timings exclude the subsequent render and differ from the typing metrics.

[Scrollback](../src/lib/scrollback.svelte.ts) now expires a chunk by advancing
the head and freeing only the expired slots. It preserves the existing limit
of up to 256 extra lines between trims. [OutputPane](../src/components/OutputPane.svelte)
tracks the first visible row and the pixel offset into it. A
[height cache](../src/lib/row-heights.ts) estimates unseen rows at one line
each and corrects the spacers as wrapped rows enter the window. The thumb
therefore estimates distant positions until those rows have been measured.
Ctrl+F looks up the matching ID in history, mounts its window, then centers the
measured row. Native selection can temporarily mount more rows for Copy.

## Keys lost immediately after Enter

The original [command field](../src/components/InputLine.svelte) disabled the
textarea until `SendInput` and `InputChainStatus` both finished. A simulated
60 ms delay per call disabled the field for 123 ms. The next key went to the
document body. The browser also dropped the key when only the status response
was held after a successful send.

Submission now records history and clears or selects the submitted command
before the first wait. The textarea stays editable, the Send button guards
against duplicate requests and status refreshes run in the background. A
second Enter during the send itself leaves the draft in place. The regular
[input tests](input.spec.ts) hold both requests independently and verify that
the next draft survives with either value of `KeepInputOnSend`.
