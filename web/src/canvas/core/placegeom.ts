// Where new windows go and the sizes they come in, as plain geometry (no DOM): canvas.ts places with it, the Tidy
// command lays lanes out with it, and placegeom.check.ts checks it without a browser.
import type { Rect } from './items';

/** Positions and default sizes sit on this grid; GAP is the space between a window and the next in its lane. */
export const GRID = 16,
  GAP = 24;
/** Default window widths: every kind starts at the nearest of these (phones clamp to the screen). */
export const W = { S: 256, M: 416, L: 460 } as const;

export const snap = (n: number) => Math.round(n / GRID) * GRID;
const snapUp = (n: number) => Math.ceil(n / GRID) * GRID; // never closer than asked: a gap stays at least GAP

/** The lane's column: one GAP right of the source, on the grid. */
const laneX = (src: Rect) => snapUp(src.x + src.w + GAP);

/** A window made by `src` (a card, or a window it came from) goes in `src`'s lane: a column one GAP to its right,
 *  top-aligned with it, filled downward in creation order. The slot is the first one down the column where a `w`×`h`
 *  window clears everything in `others` that overlaps the column (with GAP round it). */
export function laneSlot(src: Rect, others: Rect[], w: number, h: number): Rect {
  const x = laneX(src);
  let y = snap(src.y);
  const col = others.filter(o => o.x < x + w + GAP && o.x + o.w + GAP > x).sort((a, b) => a.y - b.y);
  for (const o of col) if (o.y < y + h + GAP && o.y + o.h + GAP > y) y = snapUp(o.y + o.h + GAP);
  return { x, y, w, h };
}

/** Tidy: the source on the grid, its lane's windows (in the order given) stacked in one column to its right, GAP
 *  apart, top-aligned with it. Returns the source's spot, then each window's. */
export function tidyLane(src: Rect, rs: Rect[]): Rect[] {
  const s = { ...src, x: snap(src.x), y: snap(src.y) },
    x = laneX(s);
  let y = s.y;
  return [
    s,
    ...rs.map(r => {
      const at = { ...r, x, y };
      y = snapUp(y + r.h + GAP);
      return at;
    }),
  ];
}
