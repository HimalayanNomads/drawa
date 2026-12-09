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

/** How far down a lane goes before it wraps: the source's height, or a session card's default height if that's more.
 *  Not the viewport's: the same canvas opens on other screens. */
const LANE_H = 608;
const laneBottom = (src: Rect) => snap(src.y) + Math.max(src.h, LANE_H);

/** A window made by `src` (a card, or a window it came from) goes in `src`'s lane: columns right of it, top-aligned
 *  with it, each filled downward in creation order until the lane's height (`laneBottom`), then a new column one GAP
 *  right of the widest window in the last. The slot is the first one where a `w`×`h` window clears everything in
 *  `others` that overlaps its column (with GAP round it); a window taller than the lane takes an empty column alone. */
export function laneSlot(src: Rect, others: Rect[], w: number, h: number): Rect {
  const top = snap(src.y),
    bottom = laneBottom(src);
  for (let x = laneX(src); ; ) {
    const col = others.filter(o => o.x < x + w + GAP && o.x + o.w + GAP > x).sort((a, b) => a.y - b.y);
    let y = top;
    for (const o of col) if (o.y < y + h + GAP && o.y + o.h + GAP > y) y = snapUp(o.y + o.h + GAP);
    if (y === top || y + h <= bottom) return { x, y, w, h };
    // the fallback `x` (nothing in the band, only something just under it) still steps a GAP: the loop always ends
    const right = col.filter(o => o.y < bottom && o.y + o.h + GAP > top).map(o => o.x + o.w);
    x = snapUp(Math.max(x, ...right) + GAP);
  }
}

/** Tidy: the source on the grid, its lane's windows (in the order given) stacked GAP apart in columns to its right,
 *  top-aligned with it, wrapping as `laneSlot` does. Returns the source's spot, then each window's. */
/** The order Tidy lays `rs` out in: by column, then top to bottom, the way tidyLane fills them, so tidying an
 *  already tidy lane changes nothing (row by row, a wrapped lane came out shuffled on every Tidy). */
export const laneOrder = (rs: Rect[]) =>
  rs.map((_, index) => index).sort((a, b) => rs[a].x - rs[b].x || rs[a].y - rs[b].y);
export function tidyLane(src: Rect, rs: Rect[]): Rect[] {
  const s = { ...src, x: snap(src.x), y: snap(src.y) },
    bottom = laneBottom(s);
  let x = laneX(s),
    y = s.y,
    colW = 0;
  return [
    s,
    ...rs.map(r => {
      if (y > s.y && y + r.h > bottom) {
        x = snapUp(x + colW + GAP);
        y = s.y;
        colW = 0;
      }
      const at = { ...r, x, y };
      colW = Math.max(colW, r.w);
      y = snapUp(y + r.h + GAP);
      return at;
    }),
  ];
}
