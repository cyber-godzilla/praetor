import type { Line } from "./store.svelte";

const TRIM_CHUNK = 256;

// Sequence numbers belong to a tab and never move when history expires.
// Only the bounds need to be reactive. The ring stores immutable line payloads
// except for suppressed rows, which carry their own reactive reveal state.
export class Scrollback {
  private slots: Line[] = [];
  private capacity = 0;
  first = $state(0);
  end = $state(0);

  get length() {
    return this.end - this.first;
  }

  at(index: number): Line | undefined {
    if (index < 0) index += this.length;
    if (index < 0 || index >= this.length) return undefined;
    return this.slots[(this.first + index) % this.capacity];
  }

  append(line: Line, cap: number) {
    const capacity = cap > 0 ? cap + TRIM_CHUNK : Infinity;
    // A settings change is the only time existing rows need to move.
    if (capacity !== this.capacity) {
      const slots: Line[] = [];
      const first = this.length >= capacity ? this.end - cap + 1 : this.first;
      for (let i = first; i < this.end; i++) slots[i % capacity] = this.slots[i % this.capacity];
      this.slots = slots;
      this.capacity = capacity;
      this.first = first;
    }
    if (this.length === this.capacity) {
      // Free expired references but leave every surviving slot in place.
      for (let i = 0; i <= TRIM_CHUNK; i++) {
        delete this.slots[(this.first + i) % this.capacity];
      }
      this.first += TRIM_CHUNK + 1;
    }
    this.slots[this.end % this.capacity] = line;
    this.end++;
  }

  // Absolute half-open range, so a detached reader can keep the same rows
  // through a trim. Search uses the entire range, rendering just a window.
  range(start = this.first, end = this.end): Line[] {
    const rows: Line[] = [];
    for (let i = Math.max(start, this.first); i < Math.min(end, this.end); i++) {
      rows.push(this.slots[i % this.capacity]);
    }
    return rows;
  }

  // IDs increase globally and may have gaps in filtered tabs.
  indexOfID(id: number): number {
    let low = this.first;
    let high = this.end;
    while (low < high) {
      const mid = Math.floor((low + high) / 2);
      if (this.slots[mid % this.capacity].id < id) low = mid + 1;
      else high = mid;
    }
    return low < this.end && this.slots[low % this.capacity].id === id ? low : -1;
  }
}
