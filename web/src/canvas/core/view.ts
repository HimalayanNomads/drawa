// The canvas's viewport: pan and zoom. Items are absolutely positioned in #world, in world coordinates; #world
// carries the view transform. Every item carries class "item" and data-kind (session, file, run, diagram,
// plan, note, ...): that's all the canvas, the minimap and the saved layout need to know about it.
// The items themselves are canvas/core/items.ts, dragging canvas/core/drag.ts, where new ones go canvas/core/placement.ts.
import { $, LUCIDE, make, perFrame } from '../../lib/dom';
import { onPrefs, type Prefs, prefs, setPrefs } from '../../lib/prefs';
import { segmented } from '../../lib/select';

export const stage = $('#stage');
export const world = $('#world');
const inkworld = $('#inkworld'); // drawing layer: same transform, stacked above every item
export const view = { x: 0, y: 0, k: 1 };
// Fit may go below MIN, so a canvas spread past ~9000px shows whole; from there the wheel can zoom in but not out.
// ponytail: FIT_MIN still cuts off a canvas wider than ~45000px (its middle shows)
const MIN = 0.15,
  MAX = 2;
export const FIT_MIN = 0.03;
/** A zoom level within the wheel's range. */
export const clampZoom = (k: number) => Math.min(MAX, Math.max(MIN, k));

let listeners: ((viewOnly: boolean) => void)[] = [];
/** Called (once per frame) after any view change or item move (minimap, arrows, layout saving). `viewOnly`: only
 *  the pan/zoom changed since last time, nothing moved on the canvas; world-space things can skip their work.
 *  `signal`: stops it. */
export function onChange(f: (viewOnly: boolean) => void, signal?: AbortSignal) {
  listeners.push(f);
  signal?.addEventListener('abort', () => (listeners = listeners.filter(g => g !== f)));
}
let queued = false,
  moved = false;
/** Something on the canvas moved or the view changed: the listeners run once, on the next frame. */
export function changed(viewOnly = false) {
  if (!viewOnly) moved = true;
  if (queued) return;
  queued = true;
  requestAnimationFrame(() => {
    queued = false;
    const v = !moved;
    moved = false;
    listeners.forEach(f => f(v));
  });
}

// The background pattern (dots, grid lines or none: <html data-bg>, styled in canvas.css): a layer one cell bigger
// than the screen, moved by a transform (the offset modulo a cell), so a pan
// only moves a composited layer instead of repainting a full-screen background. Its spacing (a repaint) changes
// only with the zoom; dots and lines stay 1px at any zoom, as before.
// ponytail: during a glide the grid shifts by the offset modulo a cell, not the whole way the world flies (a
// slight drift for .45s); exact at rest. A JS-driven glide would fix it if anyone notices.
const grid = stage.insertBefore(make('div', 'grid'), world);
const zLabel = $('#z-label');
let gridG = 0,
  lastHair = '';
/** Apply the view (pan and zoom) to the canvas layers and the background pattern; `glide` animates it. */
export function apply(glide = false) {
  for (const el of [world, inkworld, stage]) el.classList.toggle('glide', glide);
  if (glide)
    setTimeout(() => {
      for (const el of [world, inkworld, stage]) el.classList.remove('glide');
    }, 460);
  // whole device pixels: a fractional pan offset moves 1px borders across pixel boundaries, so they blink while panning
  const px = (a: number) => Math.round(a * devicePixelRatio) / devicePixelRatio;
  world.style.transform = inkworld.style.transform = `translate(${px(view.x)}px, ${px(view.y)}px) scale(${view.k})`;
  // zoomed out far enough that a 1px outline scales under one screen pixel, Chrome drops it: windows' outlines get just
  // enough whole device pixels to stay one screen pixel wide (it steps a few times, so it rarely re-lays out)
  const hair = view.k * devicePixelRatio >= 1 ? '1px' : `${Math.ceil(1 / view.k) / devicePixelRatio}px`;
  if (hair !== lastHair) world.style.setProperty('--hair', (lastHair = hair));
  const g = 16 * view.k, // the placement grid (placegeom.ts GRID)
    mod = (a: number) => (((a % g) + g) % g) - g,
    half = g / 2; // marks sit mid-cell (canvas.css), so the layer starts half a cell early to put them on grid points
  if (g !== gridG) {
    grid.style.backgroundSize = `${g}px ${g}px`;
    gridG = g;
    zLabel.textContent = `${Math.round(view.k * 100)}%`;
    grid.hidden = view.k < MIN;
  } // (under MIN the pattern is a grey haze)
  grid.style.transform = `translate(${px(mod(view.x - half))}px, ${px(mod(view.y - half))}px)`;
  changed(true);
}
const bgSel = $<HTMLSelectElement>('#canvas-bg');
bgSel.replaceChildren(
  ...(
    [
      ['dots', 'Dots'],
      ['grid', 'Grid'],
      ['plain', 'Plain'],
    ] as const
  ).map(([value, textContent]) => {
    const option = Object.assign(document.createElement('option'), { value, textContent });
    option.dataset.icon = { dots: LUCIDE.canvasDots, grid: LUCIDE.canvasGrid, plain: LUCIDE.canvasPlain }[value];
    return option;
  }),
);
bgSel.onchange = () => setPrefs({ canvasBg: bgSel.value as 'dots' | 'grid' | 'plain' });
segmented(bgSel);
const syncBg = () => {
  bgSel.value = document.documentElement.dataset.bg = prefs().canvasBg;
};
onPrefs(syncBg);
syncBg();

// The canvas's color (<html data-tint>, the --tint-* colors in tokens.css): a few calm ones, not a free picker.
// Also picked from Ctrl+K (main.ts).
export const TINTS: Record<Prefs['canvasTint'], string> = {
  default: 'Default',
  paper: 'Paper',
  cool: 'Cool',
  sage: 'Sage',
  slate: 'Slate',
};
/** A small square of a tint's color, for its menu row and Settings button. */
export const tintSwatch = (tint: Prefs['canvasTint']) =>
  `<span class="tint-swatch" style="background:var(--tint-${tint})"></span>`;
const tintSel = $<HTMLSelectElement>('#canvas-tint');
tintSel.replaceChildren(
  ...Object.entries(TINTS).map(([value, title]) => {
    const option = Object.assign(document.createElement('option'), { value, title });
    option.dataset.icon = tintSwatch(value as Prefs['canvasTint']);
    return option;
  }),
);
tintSel.onchange = () => setPrefs({ canvasTint: tintSel.value as Prefs['canvasTint'] });
segmented(tintSel);
const syncTint = () => {
  tintSel.value = document.documentElement.dataset.tint = prefs().canvasTint;
};
onPrefs(syncTint);
syncTint();

/** For input that fires many times a frame (pointer pans, wheels, trackpads): the view updates now, the DOM once a frame. */
export const applySoon = perFrame(() => apply());

/** Zoom to `k` around screen point (cx, cy), keeping that point still. Doesn't apply it: call apply(). */
export function zoomView(k: number, cx: number, cy: number, settle = true) {
  k = Math.min(MAX, Math.max(Math.min(MIN, view.k), k)); // under MIN (a fit): no further out
  view.x = cx - (cx - view.x) * (k / view.k);
  view.y = cy - (cy - view.y) * (k / view.k);
  view.k = k;
  clearTimeout(settling); // a settle still pending from a wheel would cut into this zoom too
  if (!settle) return;
  // once the zoom comes to rest it moves to the nearest crisp level: the 16px grid then lands on whole screen
  // pixels, so a window's 1px outline is as sharp on its right as on its left (at 1.5x scaling, any other zoom
  // puts one side between pixels); not during the gesture, where snapping would swallow small trackpad steps
  settling = setTimeout(() => {
    const crisp = crispZoom(view.k);
    if (crisp === view.k) return;
    zoomView(crisp, cx, cy, false);
    apply();
  }, 160);
}
let settling = 0;
/** The zoom nearest `k` at which the 16px grid falls on whole device pixels. */
export const crispZoom = (k: number) => {
  if (k < MIN) return k; // a fit below the wheel's range stays as it is: clamping would lift it to MIN
  const step = 16 * devicePixelRatio;
  return clampZoom(Math.round(k * step) / step) || k;
};
/** Zoom to `k` around a screen point (the middle of the screen by default) and apply it. */
export function zoomAt(k: number, cx = innerWidth / 2, cy = innerHeight / 2, glide = false) {
  // a glide goes straight to the crisp level: a settle would snap it mid-animation
  zoomView(glide ? crispZoom(k) : k, cx, cy, !glide);
  apply(glide);
}

/** A screen point in canvas units. */
export const toWorld = (cx: number, cy: number) => ({ x: (cx - view.x) / view.k, y: (cy - view.y) / view.k });
/** The middle of the screen in canvas units. */
export const viewCenter = () => ({ x: (innerWidth / 2 - view.x) / view.k, y: (innerHeight / 2 - view.y) / view.k });

addEventListener('resize', () => changed());
