// Where things go and where to look: a new window's spot (its source's lane, or the middle of the view, then the
// nearest free spot on the grid), windows made at a spot, and bringing an item (or everything) into view.
import { loading } from '../../lib/store';
import { bulking, claim, occupied, onCanvas, overlaps, placed, type Rect, rect } from './items';
import { GRID, laneSlot, snap } from './placegeom';
import { apply, clampZoom, FIT_MIN, view, viewCenter } from './view';

/** The free spot nearest to `r` (in any direction, on the grid) where it overlaps nothing. Searches rings outward
 *  and stops at the first ring with a free spot. */
export function nearestFree(r: Rect, step = GRID, reach = 90): Rect {
  r = { ...r, x: snap(r.x), y: snap(r.y) };
  const near = { x: r.x - reach * step, y: r.y - reach * step, w: r.w + 2 * reach * step, h: r.h + 2 * reach * step };
  const others = occupied().filter(o => overlaps(near, o)); // only what the search can bump into
  if (!others.some(o => overlaps(r, o))) return claim(r);
  for (let ring = 1; ring <= reach; ring++) {
    let best: Rect | null = null,
      bd = Infinity;
    for (let i = -ring; i <= ring; i++)
      for (let j = -ring; j <= ring; j++) {
        if (Math.max(Math.abs(i), Math.abs(j)) !== ring) continue; // this ring's edge only
        const d = Math.hypot(i, j * 1.3); // a little cheaper sideways than up or down: reading order
        if (d >= bd) continue;
        const c = { ...r, x: r.x + i * step, y: r.y + j * step };
        if (!others.some(o => overlaps(c, o))) {
          best = c;
          bd = d;
        }
      }
    if (best) return claim(best);
  }
  return claim(r); // ponytail: a canvas packed solid for ~1500px round the spot gets an overlap; search wider if that happens
}
/** Where a window made beside `from` (an item) or at `from` (a spot: a drop, a paste) goes instead of its lane or a
 *  free spot, or null (items/group/group.ts: inside the group `from` is in). */
let spawnHook: (from: HTMLElement | Rect, w: number, h: number) => Rect | null = () => null;
/** Register where windows made beside an item or at a spot go instead (a group's frame takes them in). */
export const spawnIn = (f: typeof spawnHook) => {
  spawnHook = f;
};
/** Where a new window goes. Made by an item (a card, the window it came from): the next slot in that item's lane, a
 *  column to its right (placegeom.ts), or inside its group (spawnIn). Made from nothing: the middle of the view. Then
 *  the nearest free spot, on the grid, and (outside bulk work and restore) the view moves to show it if you were
 *  looking at its source. `w`: one of W's widths, clamped to a phone's screen. Saved rects skip this: callers pass
 *  `saved ?? spotBeside(…)`. */
export function spotBeside(from: HTMLElement | null | undefined, w: number, h: number): Rect {
  w = Math.min(w, innerWidth - 32);
  const src = from ? rect(from) : null,
    c = viewCenter();
  const r =
    from && src
      ? (spawnHook(from, w, h) ?? nearestFree(laneSlot(src, occupied(), w, h)))
      : nearestFree({ x: c.x - w / 2, y: c.y - h / 2, w, h });
  if (!bulking() && !loading() && (!from || !src || !onCanvas(from) || inView(src))) reveal(r);
  return r;
}
/** At `r`, or the nearest free spot to it; inside the group whose frame holds `r`'s corner or middle. */
export const spotAt = (r: Rect): Rect => spawnHook(r, r.w, r.h) ?? nearestFree(r);
/** Is any of `r` (canvas units) on screen? View math only, no layout read. */
const inView = (r: Rect) =>
  r.x * view.k + view.x < innerWidth &&
  (r.x + r.w) * view.k + view.x > 0 &&
  r.y * view.k + view.y < innerHeight &&
  (r.y + r.h) * view.k + view.y > 0;
/** Pan (no zoom) just enough to show `r`'s top-left part, clear of the toolbar; nothing when it's already in view. */
export function reveal(r: Rect, pad = 32, top = 64) {
  const left = r.x * view.k + view.x,
    topEdge = r.y * view.k + view.y;
  // too big to show whole: its top-left part
  const right = Math.min(left + r.w * view.k, left + innerWidth - 2 * pad),
    bottom = Math.min(topEdge + r.h * view.k, topEdge + innerHeight - top - pad);
  const dx = left < pad ? pad - left : right > innerWidth - pad ? innerWidth - pad - right : 0;
  const dy = topEdge < top ? top - topEdge : bottom > innerHeight - pad ? innerHeight - pad - bottom : 0;
  if (!dx && !dy) return;
  view.x += dx;
  view.y += dy;
  apply(true);
}

/** Bring `el` to the middle of the screen. The zoom stays, unless the window would be too small to read (under
 *  50%) or wouldn't fit: then it zooms to fit the window, never past 100%. */
export function centerOn(el: HTMLElement, glide = true) {
  const r = rect(el);
  const fits = Math.min((innerWidth - 32) / r.w, (innerHeight - 96) / r.h);
  if (view.k < 0.5 || view.k > fits) view.k = clampZoom(Math.min(1, fits));
  view.x = innerWidth / 2 - (r.x + r.w / 2) * view.k;
  view.y = innerHeight / 2 - (r.y + r.h / 2) * view.k;
  apply(glide);
}

/** Zoom to show everything (or just `rs`, e.g. the selection). */
export function fit(glide = true, rs = placed().map(rect)) {
  if (!rs.length) return;
  const x0 = Math.min(...rs.map(r => r.x)),
    y0 = Math.min(...rs.map(r => r.y));
  const x1 = Math.max(...rs.map(r => r.x + r.w)),
    y1 = Math.max(...rs.map(r => r.y + r.h));
  const pad = 80,
    top = 64; // keep clear of the toolbar
  const k = Math.max(
    FIT_MIN,
    Math.min((innerWidth - pad * 2) / (x1 - x0), (innerHeight - top - pad * 2) / (y1 - y0), 1),
  );
  view.k = k;
  view.x = (innerWidth - (x1 - x0) * k) / 2 - x0 * k;
  view.y = top + (innerHeight - top - (y1 - y0) * k) / 2 - y0 * k;
  apply(glide);
}
