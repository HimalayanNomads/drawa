// Where new windows go and the sizes they come in, as plain geometry (no DOM): placement.ts places with it, the Tidy
// command lays lanes out with it, and placegeom.check.ts checks it without a browser.
import type { Rect } from './items';

/** Positions and default sizes sit on this grid; GAP is the space between a window and the next in its lane. */
export const GRID = 16,
  GAP = 24;
/** Default window widths: every kind starts at the nearest of these (phones clamp to the screen). */
export const W = { S: 256, M: 416, L: 460 } as const;
/** A sub-agent window's default height: its header, the folded task, a few rows of activity and its message box. Two
 *  stack in a lane (288, a GAP rounded up to 32 on the grid, 288: 608, LANE_H exactly), so a card's agents don't each take a column. */
export const AGENT_H = 288;

export const snap = (n: number) => Math.round(n / GRID) * GRID;
export const snapUp = (n: number) => Math.ceil(n / GRID) * GRID; // never closer than asked: a gap stays at least GAP

/** The lane's column: one GAP right of the source, on the grid. */
const laneX = (src: Rect) => snapUp(src.x + src.w + GAP);

/** How far down a lane goes before it wraps: the source's height, or a session card's default height if that's more.
 *  Not the viewport's: the same canvas opens on other screens. */
export const LANE_H = 608;
const laneBottom = (src: Rect) => snap(src.y) + Math.max(src.h, LANE_H);

/** A window made by `src` (a card, or a window it came from) goes in `src`'s lane: columns right of it, top-aligned
 *  with it, each filled downward in creation order until the lane's height (`laneBottom`), then a new column one GAP
 *  right of the widest window in the last. The slot is the first one where a `w`×`h` window clears everything in
 *  `others` that overlaps its column (with GAP round it); a window taller than the lane takes an empty column alone. */
export function laneSlot(src: Rect, others: Rect[], w: number, h: number): Rect {
  const top = snap(src.y),
    bottom = laneBottom(src);
  for (let x = laneX(src); ; ) {
    const { column, y } = clear(others, x, top, w, h);
    if (y === top || y + h <= bottom) return { x, y, w, h };
    x = pastColumn(column, x, top, bottom);
  }
}
/** What in `others` overlaps the column at `x` for a `w` wide window (with GAP round it), top to bottom, and the
 *  first y from `y` down where a `w`×`h` window clears it. */
function clear(others: Rect[], x: number, y: number, w: number, h: number) {
  const column = others
    .filter(other => other.x < x + w + GAP && other.x + other.w + GAP > x)
    .sort((above, below) => above.y - below.y);
  for (const other of column)
    if (other.y < y + h + GAP && other.y + other.h + GAP > y) y = snapUp(other.y + other.h + GAP);
  return { column, y };
}
/** The next column: one GAP right of `x` and of whatever in `column` reaches into the lane's band. The fallback `x`
 *  (nothing in the band, only something just under it) still steps a GAP, so the callers' loops always end. */
const pastColumn = (column: Rect[], x: number, top: number, bottom: number) =>
  snapUp(
    Math.max(
      x,
      ...column.filter(other => other.y < bottom && other.y + other.h + GAP > top).map(other => other.x + other.w),
    ) + GAP,
  );

/** The order Tidy lays `rects` out in: by column, then top to bottom, the way tidyLane fills them, so tidying an
 *  already tidy lane changes nothing (row by row, a wrapped lane came out shuffled on every Tidy). */
export const laneOrder = (rects: Rect[]) =>
  rects
    .map((_, index) => index)
    .sort((first, second) => rects[first].x - rects[second].x || rects[first].y - rects[second].y);

/** Tidy: the source on the grid, its lane's windows (in the order given) stacked GAP apart in columns to its right,
 *  top-aligned with it, wrapping and stepping round `others` as `laneSlot` does (but never back into a gap above, so
 *  the order holds). A `locked` source stays where it is and the lane shifts with it (off the grid by under half a
 *  cell, so still clear of `others` by most of a GAP). Returns the source's spot, then each window's. */
export function tidyLane(src: Rect, rects: Rect[], others: Rect[] = [], locked = false): Rect[] {
  const source = { ...src, x: snap(src.x), y: snap(src.y) },
    bottom = laneBottom(source),
    dx = locked ? src.x - source.x : 0,
    dy = locked ? src.y - source.y : 0;
  let x = laneX(source),
    y = source.y,
    columnWidth = 0;
  return [
    locked ? src : source,
    ...rects.map(rect => {
      for (;;) {
        const found = clear(others, x, y, rect.w, rect.h);
        if (found.y === source.y || found.y + rect.h <= bottom) {
          y = found.y;
          break;
        }
        x = pastColumn(found.column, x + columnWidth, source.y, bottom);
        y = source.y;
        columnWidth = 0;
      }
      const at = { ...rect, x: x + dx, y: y + dy };
      columnWidth = Math.max(columnWidth, rect.w);
      y = snapUp(y + rect.h + GAP);
      return at;
    }),
  ];
}
