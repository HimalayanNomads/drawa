// Where things go and where to look: a new window's spot (its source's lane, or the middle of the view, then the
// nearest free spot on the grid), windows made at a spot, and bringing an item (or everything) into view.
import { phone } from '../../lib/dom';
import { loading } from '../../lib/store';
import { inkRoom } from '../ink/inksel';
import { bulking, claim, occupied, onCanvas, overlaps, placed, type Rect, rect, savedRect } from './items';
import { GRID, laneSlot, snap } from './placegeom';
import { apply, clampZoom, FIT_MIN, view, viewCenter } from './view';

/** What a phone's toolbars take of the screen, at the top and at the bottom (styles/chrome.css). */
export const BARS = 60;

/** How many grid steps out `nearestFree` looks. */
const REACH = 90;
/** The free spot nearest to `r` (in any direction, on the grid) where it overlaps no window and no drawing. Searches
 *  rings outward and stops at the first ring with a free spot. `source`: the rect of what it's made by, if anything. */
export function nearestFree(r: Rect, source: Rect | null = null): Rect {
  const step = GRID,
    reach = REACH;
  r = { ...r, x: snap(r.x), y: snap(r.y) };
  const near = { x: r.x - reach * step, y: r.y - reach * step, w: r.w + 2 * reach * step, h: r.h + 2 * reach * step };
  const others = [...occupied(), ...inkRoom(source, r)].filter(o => overlaps(near, o)); // only what the search can bump into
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
 *  looking at its source (not on a phone: there it would push the chat you're typing in off the screen). `w`: one of W's widths, clamped to a phone's screen. A window that comes back to a kept
 *  spot asks `comeBack()` instead. */
export function spotBeside(
  from: HTMLElement | null | undefined,
  w: number,
  h: number,
  joins: HTMLElement | null | undefined = from, // whose group it goes into, when not `from`'s (canvas_create's `near`)
): Rect {
  w = Math.min(w, innerWidth - 32);
  const src = from ? rect(from) : null,
    center = viewCenter();
  const spot =
    from && src
      ? ((joins && spawnHook(joins, w, h)) ?? nearestFree(laneSlot(src, [...occupied(), ...inkRoom(src)], w, h), src))
      : nearestFree({ x: center.x - w / 2, y: center.y - h / 2, w, h });
  if (!bulking() && !loading() && (!from || !src || !onCanvas(from) || (inView(src) && !phone.matches)))
    revealRect(spot);
  return spot;
}

/** A window's recorded spot (a parked window's, one kept for a rebuild or a reopened card) with where its card was when
 *  the window got that spot, and whether you put it there by hand. `card` is in memory only: a reload restores saved
 *  spots as they are, then anchors them to where the card is. `hand` is saved (optional: older layouts lack it). */
export type Spot = Rect & {
  card?: { x: number; y: number };
  hand?: boolean;
};
const anchors = new WeakMap<HTMLElement, Required<Pick<Spot, 'card' | 'hand'>>>();
/** Cards whose windows are being made again right now (a log rebuilt after a stream gap), with how many rebuilds of
 *  each are running. */
const rebuilds = new WeakMap<HTMLElement, number>();
/** An item's spot from its styles: no layout read, so it's cheap during a replay. */
const topLeft = (el: HTMLElement) => ({ x: parseFloat(el.style.left) || 0, y: parseFloat(el.style.top) || 0 });
/** `win` just got its spot beside `card` (made, restored, back in its lane), or you put it there (`hand`). */
export const anchor = (win: HTMLElement, card: HTMLElement, hand = false) =>
  anchors.set(win, { card: topLeft(card), hand });
/** Has `win` got an anchor (one of the windows that can come back)? */
export const anchored = (win: HTMLElement) => anchors.has(win);
/** `win`'s spot to keep for when it comes back. */
export const spotOf = (win: HTMLElement): Spot => ({ ...savedRect(win), ...anchors.get(win) });
/** `win`'s spot as saved in the layout: its rect, and `hand` only when you placed it (never `card`). */
export const handSpot = (win: HTMLElement): Spot =>
  anchors.get(win)?.hand ? { ...savedRect(win), hand: true } : savedRect(win);
/** Run `work`, which drops `card`'s windows and makes them again: each comes back exactly where it is now. */
export async function rebuilding<Result>(card: HTMLElement, work: () => Promise<Result>): Promise<Result> {
  rebuilds.set(card, (rebuilds.get(card) ?? 0) + 1);
  try {
    return await work();
  } finally {
    const left = (rebuilds.get(card) ?? 1) - 1;
    if (left) rebuilds.set(card, left);
    else rebuilds.delete(card);
  }
}
/** Where a window of `card`'s that comes back goes (a finished agent reopened, a reopened card's Files window, a
 *  plan): nothing kept, a new slot; restoring the layout, rebuilding the card, or kept before anchors existed, exactly
 *  the kept spot; otherwise a window you placed by hand keeps its offset from the card, and any other takes the next
 *  slot in the card's lane at its kept size. */
export function comeBack(card: HTMLElement, kept: Spot | undefined, w: number, h: number): Rect {
  if (!kept) return spotBeside(card, w, h);
  const { x, y, w: keptW, h: keptH, min } = kept,
    keptRect = { x, y, w: keptW, h: keptH, min };
  if (loading() || rebuilds.has(card) || !kept.card) return keptRect;
  const now = topLeft(card),
    offsetX = now.x - kept.card.x,
    offsetY = now.y - kept.card.y;
  // a spot the lane handed out goes stale as the lane changes (windows closed, the card moved), so only one you placed
  // by hand is kept, following the card; any other takes the lane's next slot now (re-slotted: no `min`, callers keep
  // the window's own collapsed state)
  if (!kept.hand) return spotBeside(card, keptW, keptH);
  return !offsetX && !offsetY ? keptRect : nearestFree({ ...keptRect, x: x + offsetX, y: y + offsetY });
}
/** At `r`, or the nearest free spot to it; inside the group whose frame holds `r`'s corner or middle. */
export const spotAt = (r: Rect): Rect => spawnHook(r, r.w, r.h) ?? nearestFree(r);
/** Is any of `r` (canvas units) on screen? View math only, no layout read. */
const inView = (r: Rect) =>
  r.x * view.k + view.x < innerWidth &&
  (r.x + r.w) * view.k + view.x > 0 &&
  r.y * view.k + view.y < innerHeight &&
  (r.y + r.h) * view.k + view.y > 0;
/** The part of the canvas on screen now. */
export const seenNow = (): Rect => ({
  x: -view.x / view.k,
  y: -view.y / view.k,
  w: innerWidth / view.k,
  h: innerHeight / view.k,
});
/** How much of `r` is on screen, 0 to 1. */
export function shareInView(r: Rect) {
  const seen = seenNow();
  const across = Math.min(r.x + r.w, seen.x + seen.w) - Math.max(r.x, seen.x),
    down = Math.min(r.y + r.h, seen.y + seen.h) - Math.max(r.y, seen.y);
  return across > 0 && down > 0 ? (across * down) / (r.w * r.h) : 0;
}
/** Bring all of `r` into view: a pan when it fits at this zoom, else zoomed out to fit. */
export function showRect(r: Rect) {
  const seen = seenNow();
  if (r.w > seen.w - 64 / view.k || r.h > seen.h - 96 / view.k) fit(true, [r]);
  else revealRect(r);
}
/** Pan (no zoom) just enough to show `r`'s top-left part, clear of the toolbar; nothing when it's already in view. */
export function revealRect(r: Rect) {
  const [pad, top, foot] = phone.matches ? [16, BARS, BARS] : [32, 64, 32];
  const left = r.x * view.k + view.x,
    topEdge = r.y * view.k + view.y;
  // too big to show whole: its top-left part
  const right = Math.min(left + r.w * view.k, left + innerWidth - 2 * pad),
    bottom = Math.min(topEdge + r.h * view.k, topEdge + innerHeight - top - foot);
  const dx = left < pad ? pad - left : right > innerWidth - pad ? innerWidth - pad - right : 0;
  const dy = topEdge < top ? top - topEdge : bottom > innerHeight - foot ? innerHeight - foot - bottom : 0;
  if (!dx && !dy) return;
  view.x += dx;
  view.y += dy;
  apply(true);
}

/** Bring `el` to the middle of the screen. The zoom stays, unless the window would be too small to read (under
 *  50%) or wouldn't fit: then it zooms to fit the window, never past 100%. */
export function centerOn(el: HTMLElement, glide = true) {
  const r = rect(el);
  const fits = phone.matches
    ? Math.min((innerWidth - 16) / r.w, (innerHeight - 2 * BARS) / r.h)
    : Math.min((innerWidth - 32) / r.w, (innerHeight - 96) / r.h);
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
  const [pad, top, foot] = phone.matches ? [16, BARS, BARS] : [80, 64, 0]; // keep clear of the toolbars
  const step = 16 * devicePixelRatio; // a crisp zoom (view.ts crispZoom), rounded down so everything still fits
  const k = Math.max(
    FIT_MIN,
    Math.floor(
      Math.min((innerWidth - pad * 2) / (x1 - x0), (innerHeight - top - foot - pad * 2) / (y1 - y0), 1) * step,
    ) / step,
  );
  view.k = k;
  view.x = (innerWidth - (x1 - x0) * k) / 2 - x0 * k;
  view.y = top + (innerHeight - top - foot - (y1 - y0) * k) / 2 - y0 * k;
  apply(glide);
}
