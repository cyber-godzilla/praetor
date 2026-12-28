// Unseen rows reserve one line. Cache only deviations (wrapping, rules, etc.)
// in blocks keyed by absolute scrollback position, so expiry never renumbers
// surviving measurements. A distant jump skips whole blocks.
const BLOCK = 128;

export class RowHeights {
  private blocks = new Map<number, { extra: number; rows: Map<number, number> }>();
  private oldest = 0;

  constructor(readonly estimate: number) {}

  measure(index: number, height: number): boolean {
    const key = Math.floor(index / BLOCK);
    let block = this.blocks.get(key);
    const previous = block?.rows.get(index) ?? 0;
    const extra = height - this.estimate;
    if (Math.abs(previous - extra) < 0.01) return false;
    if (!block) {
      block = { extra: 0, rows: new Map() };
      this.blocks.set(key, block);
    }
    block.extra += extra - previous;
    if (Math.abs(extra) < 0.01) block.rows.delete(index);
    else block.rows.set(index, extra);
    if (!block.rows.size) this.blocks.delete(key);
    return true;
  }

  discardBefore(first: number) {
    if (first <= this.oldest) return;
    for (const [key, block] of this.blocks) {
      if ((key + 1) * BLOCK <= first) this.blocks.delete(key);
      else if (key * BLOCK < first) {
        for (const index of block.rows.keys()) {
          if (index < first) this.measure(index, this.estimate);
        }
      }
    }
    this.oldest = first;
  }

  height(start: number, end: number): number {
    let height = (end - start) * this.estimate;
    for (const [key, block] of this.blocks) {
      const from = key * BLOCK;
      const to = from + BLOCK;
      if (from >= end || to <= start) continue;
      if (start <= from && to <= end) height += block.extra;
      else {
        for (const [index, extra] of block.rows) {
          if (index >= start && index < end) height += extra;
        }
      }
    }
    return height;
  }

  // Find the row intersecting the top edge and the distance into that row.
  locate(first: number, end: number, pixels: number) {
    let index = first;
    let offset = Math.max(0, pixels);
    while (index < end) {
      const key = Math.floor(index / BLOCK);
      const block = this.blocks.get(key);
      const limit = Math.min(end, (key + 1) * BLOCK);
      const height = (limit - index) * this.estimate + (block?.extra ?? 0);
      if (offset >= height) {
        offset -= height;
        index = limit;
        continue;
      }
      while (index < limit) {
        const row = this.estimate + (block?.rows.get(index) ?? 0);
        if (offset < row) break;
        offset -= row;
        index++;
      }
      break;
    }
    return { index, offset };
  }
}
