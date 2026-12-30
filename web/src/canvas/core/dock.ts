// Pinning a window so it stays on screen while you pan and zoom. Two ways: into the sidebar on the right (stacked,
// sharing its height), or floating anywhere on the screen (drag its tab to move it). Unpinning puts it back where
// it was on the canvas: pinned windows keep their canvas position and size in their inline styles (see rect()).
import { $, focusedIn, make } from '../../lib/dom';
import { persist } from '../../lib/store';
import { redraw } from '../graph/graph';
import { edgeGrip, swallowNext, track } from './drag';
import { exitFull } from './fullview';
import { bringToFront, byIds, holder, items, onCanvas, place, rect } from './items';
import { centerOn } from './placement';
import { changed, onChange, stage, toWorld, view, world } from './view';

// inside the stage, just under the pen's capture layer: Draw mode reaches pinned windows too (canvas.css)
const dock = holder(stage.insertBefore(make('aside', 'pinbar'), $('#ink-capture')));
let wasCompact = false;
dock.setAttribute('aria-label', 'Pinned windows');
dock.hidden = true;
edgeGrip(
  dock,
  300,
  () => shown(),
  () => changed(),
);

/** Is this window pinned to the sidebar? */
export const docked = (el: HTMLElement) => el.classList.contains('docked');

/** Show the sidebar only when something is pinned, and tell the rest of the chrome how wide it is. */
function shown() {
  dock.hidden = !dock.querySelector('.item');
  // every pinned window collapsed: just their tabs, top right, and the canvas stays usable under the rest
  const compact = !dock.querySelector(':scope > .win:not(.min)');
  dock.classList.toggle('compact', compact);
  wasCompact = compact;
  document.body.classList.toggle('has-dock', !dock.hidden && !compact);
  document.documentElement.style.setProperty('--dock-w', `${dock.offsetWidth || 420}px`);
  clearBar();
  redraw(); // arrows to pinned windows end where they sit now
}
/** The toolbar islands along the top of the screen between screen x `left` and `right` (the tools island sits at
 *  the bottom on phones: not in the way of a top edge). */
const islandsOver = (left: number, right: number) =>
  [...document.querySelectorAll('.island')]
    .map(island => island.getBoundingClientRect())
    .filter(box => box.width && box.top < innerHeight / 2 && left < box.right && right > box.left);
/** The bottom of the lowest of those islands, or 0. */
const belowBar = (left: number, right: number) => Math.max(0, ...islandsOver(left, right).map(box => box.bottom));
/** Keep the sidebar clear of the toolbar above it: the first window's tab sits beside the toolbar and its body starts
 *  just under it, so the strip left of the toolbar isn't wasted. When the sidebar scrolls (or every window is
 *  collapsed, tabs at the top right) content could slide under the toolbar, so the whole sidebar moves below it. */
// ponytail: rechecked on pin changes and resizes only; a toolbar that grows by itself (a longer project name) isn't watched
function clearBar() {
  if (dock.hidden) return;
  dock.style.top = '';
  dock.style.removeProperty('--bar-lift');
  dock.style.removeProperty('--bar-clear');
  const dockBox = dock.getBoundingClientRect(),
    bars = islandsOver(dockBox.left, dockBox.right);
  if (!bars.length) return;
  const barBottom = Math.max(...bars.map(box => box.bottom)),
    barLeft = Math.min(...bars.map(box => box.left)),
    tab = dock.querySelector<HTMLElement>(':scope > .win > .win-h');
  if (tab && !dock.classList.contains('compact')) {
    dock.style.setProperty('--bar-lift', `${Math.max(0, barBottom + 8 - dockBox.top - tab.offsetHeight)}px`);
    dock.style.setProperty('--bar-clear', `${dockBox.right - barLeft + 12}px`);
    if (dock.scrollHeight <= dock.clientHeight) return;
    dock.style.removeProperty('--bar-lift');
    dock.style.removeProperty('--bar-clear');
  }
  dock.style.top = `${barBottom + 8}px`;
}
addEventListener('resize', clearBar);
dock.addEventListener('scroll', () => redraw(), { passive: true });
onChange(viewOnly => {
  // a pinned window collapsed, opened or closed
  if (viewOnly) return;
  const compact = !dock.querySelector(':scope > .win:not(.min)');
  if (!dock.hidden && (compact !== wasCompact || !dock.querySelector('.item'))) shown();
  if (waiting && performance.now() - tried > 1000) restoreFloats();
});

/** Pin a window to the sidebar, or put a pinned one back on the canvas. */
export function toggleDock(el: HTMLElement) {
  const had = focusedIn(el); // typing in it (a file being edited): keep typing in the sidebar or back on the canvas
  if (el.classList.contains('full')) exitFull();
  if (floating(el)) unfloat(el);
  if (docked(el)) {
    el.classList.remove('docked');
    world.append(el);
    bringBack(el);
  } else {
    el.classList.add('docked');
    dock.append(el);
    el.scrollIntoView({ block: 'nearest' });
  }
  sync(el);
  shown(); // arrows to a pinned window are hidden while it's pinned
  changed();
  had?.focus({ preventScroll: true });
}

// drag a pinned window's tab: along the sidebar to reorder it, or out onto the canvas to unpin it where it's dropped
dock.addEventListener('pointerdown', e => {
  const t = e.target as Element,
    el = t.closest<HTMLElement>('.pinbar > .item'),
    head = el?.querySelector<HTMLElement>(':scope > .win-h');
  if (!el || !head || e.button !== 0 || !t.closest('.win-h') || t.closest('button, [contenteditable="plaintext-only"]'))
    return;
  const r = el.getBoundingClientRect(),
    grab = { x: e.clientX - r.left, y: e.clientY - r.top };
  track(
    head,
    e,
    (_dx, _dy, ev) => {
      el.classList.add('dragging');
      const others = [...dock.children].filter(c => c !== el && c.classList.contains('item'));
      const mids = others.map(c => {
        const b = c.getBoundingClientRect();
        return b.top + b.height / 2;
      }); // every read, then the write
      const next = others[mids.findIndex(m => ev.clientY < m)] ?? null;
      if (el.nextElementSibling !== next) dock.insertBefore(el, next);
    },
    ev => {
      if (el.classList.contains('dragging')) swallowNext('click', 0); // its closing click isn't one on the tab
      el.classList.remove('dragging');
      if (ev.type === 'pointerup' && ev.clientX < dock.getBoundingClientRect().left) {
        const p = toWorld(ev.clientX - grab.x, ev.clientY - grab.y);
        place(el, p.x, p.y);
        toggleDock(el);
      }
      shown();
      changed();
    },
    { late: true },
  );
});

/** A window's toggle button (pin, float, full view) shows whether it's on, and says what a click will do. */
export function setToggle(el: HTMLElement, cls: string, on: boolean, onTitle: string, offTitle: string) {
  const b = el.querySelector<HTMLElement>(`:scope > .win-h .${cls}`);
  if (!b) return;
  b.classList.toggle('on', on);
  b.title = on ? onTitle : offTitle;
  b.setAttribute('aria-label', b.title);
  b.setAttribute('aria-pressed', String(on));
}
/** The pin buttons' look follows the window's state. */
export function syncPin(el: HTMLElement) {
  setToggle(
    el,
    'pinbtn',
    docked(el),
    'Unpin: back to its place on the canvas (Shift+P)',
    'Pin to sidebar: stays on screen while you move around (Shift+P)',
  );
  setToggle(
    el,
    'floatbtn',
    floating(el),
    'Unstick: back to its place on the canvas (Shift+S)',
    'Stick to screen: floats where it is while you move around (Shift+S)',
  );
}
const sync = syncPin;

/* ---------- floating: stuck to the screen wherever you put it ---------- */
// in the stage (above the canvas, under full view and the pen's layer, so you can draw on it too)
const floats = holder(stage.insertBefore(make('div', 'floats'), $('.fullview') ?? $('#ink-capture')));
/** Is this window floating over the canvas (pinned to the screen)? */
export const floating = (el: HTMLElement) => el.classList.contains('floating');
/** Put a floating window at screen point (x, y), kept on screen with its tab clear of the toolbar. */
const setFloatPos = (el: HTMLElement, x: number, y: number) => {
  // a tab stays reachable: below the toolbar only where the window would slide under it, not across the whole width
  const nx = Math.min(Math.max(0, x), innerWidth - 120),
    top = belowBar(nx, nx + el.offsetWidth * (parseFloat(el.style.getPropertyValue('--fk')) || 1));
  const ny = Math.min(Math.max(top ? top + 4 : 0, y), innerHeight - 40);
  el.style.setProperty('--fx', `${Math.round(nx)}px`);
  el.style.setProperty('--fy', `${Math.round(ny)}px`);
};

/** Stick a window to the screen where it is now, or put a floating one back on the canvas. */
export function toggleFloat(el: HTMLElement) {
  if (!floating(el)) {
    if (el.classList.contains('full')) exitFull(); // first: it floats where it sits on the canvas, not at full view's corner
    const b = el.getBoundingClientRect();
    // it keeps the size it had on screen: stuck at the zoom you were at, not snapped back to 100%
    if (onCanvas(el)) el.style.setProperty('--fk', String(view.k));
    floatAt(el, b.left, b.top);
    return;
  }
  const had = focusedIn(el); // typing in it: keep typing wherever it lands
  if (el.classList.contains('full')) exitFull();
  unfloat(el);
  bringBack(el);
  sync(el);
  redraw();
  changed();
  had?.focus({ preventScroll: true });
}

/** Stick a window to the screen with its top-left at (x, y) in screen pixels; one already stuck there just moves. */
export function floatAt(el: HTMLElement, x: number, y: number) {
  const had = focusedIn(el); // typing in it: keep typing wherever it floats
  if (el.classList.contains('full')) exitFull();
  if (docked(el)) {
    el.classList.remove('docked');
    shown();
  }
  el.classList.add('floating');
  setFloatPos(el, x, y);
  if (el.parentElement !== floats) floats.append(el);
  raiseFloat(el);
  sync(el);
  redraw();
  changed();
  had?.focus({ preventScroll: true });
}
/** Back on the canvas, on top; the camera goes to it only if its spot is off screen (a window you just unpinned
 *  from next to where it belongs shouldn't send the view flying). */
function bringBack(el: HTMLElement) {
  bringToFront(el);
  const r = rect(el),
    x = (r.x + r.w / 2) * view.k + view.x,
    y = (r.y + r.h / 2) * view.k + view.y;
  if (x < 0 || y < 0 || x > innerWidth || y > innerHeight) centerOn(el);
}
/** Put a floating window back on the canvas, where it was. */
function unfloat(el: HTMLElement) {
  el.classList.remove('floating');
  el.style.removeProperty('--fk');
  world.append(el);
  sync(el);
}
let zf = 0;
/** Bring a floating window above the other floating ones. */
const raiseFloat = (el: HTMLElement) => {
  el.style.setProperty('--fz', String(++zf));
};

// move a floating window by its tab (the canvas's own dragging is for windows on the canvas)
floats.addEventListener('pointerdown', e => {
  const t = e.target as Element,
    el = t.closest<HTMLElement>('.floating');
  if (!el) return;
  raiseFloat(el);
  if (e.button !== 0 || !t.closest('.win-h') || t.closest('button, [contenteditable="plaintext-only"]')) return;
  const sx = parseFloat(el.style.getPropertyValue('--fx')),
    sy = parseFloat(el.style.getPropertyValue('--fy'));
  let moved = false;
  el.classList.add('dragging');
  track(
    el.querySelector<HTMLElement>('.win-h')!,
    e as PointerEvent,
    (dx, dy) => {
      moved = true;
      setFloatPos(el, sx + dx, sy + dy);
      redraw();
    },
    () => {
      if (moved) swallowNext('click', 0);
      el.classList.remove('dragging');
      changed();
    },
    { late: true },
  );
});

// a smaller window (a phone turned, a smaller screen): keep every floating window's tab reachable
addEventListener('resize', () => {
  for (const el of floats.querySelectorAll<HTMLElement>(':scope > .floating'))
    setFloatPos(el, parseFloat(el.style.getPropertyValue('--fx')), parseFloat(el.style.getPropertyValue('--fy')));
});

type Float = { id: string; x: number; y: number; k?: number }; // k: the zoom it was stuck at (older layouts: 1)
// saved pins and floats whose windows aren't on the canvas (yet): kept and written back, so a window that loads late
// (or failed to load once) is still pinned when it shows up. ponytail: kept forever if it never does (a few bytes).
let waitFloat: Float[] = [],
  waitDock: string[] = [],
  waiting = false,
  tried = 0;
/** Float the saved floating windows that exist now; the rest wait until they show up. */
function restoreFloats() {
  tried = performance.now();
  const ids = byIds();
  waitFloat = waitFloat.filter(f => {
    const el = ids.get(f.id);
    if (el && !floating(el)) {
      el.classList.add('floating');
      if (f.k && f.k !== 1) el.style.setProperty('--fk', String(f.k));
      setFloatPos(el, f.x, f.y);
      floats.append(el);
      raiseFloat(el);
      sync(el);
    }
    return !el;
  });
  waitDock = waitDock.filter(id => {
    const el = ids.get(id);
    if (el && !docked(el)) {
      el.classList.add('docked');
      dock.append(el);
      sync(el);
    }
    return !el;
  });
  waiting = !!(waitFloat.length || waitDock.length);
  shown();
}
persist(
  'floating',
  () => [
    ...items()
      .filter(floating)
      .map(el => ({
        id: el.dataset.id!,
        x: parseFloat(el.style.getPropertyValue('--fx')),
        y: parseFloat(el.style.getPropertyValue('--fy')),
        k: parseFloat(el.style.getPropertyValue('--fk')) || 1,
      })),
    ...waitFloat,
  ],
  (list: Float[]) => {
    waitFloat = list;
    restoreFloats();
  },
  2,
);

// saved with the layout: which windows are pinned, in order, and the sidebar's width (after the windows exist)
persist(
  'dock',
  () => ({
    ids: [
      ...items()
        .filter(docked)
        .map(el => el.dataset.id!),
      ...waitDock,
    ],
    w: dock.style.width || undefined,
  }),
  (v: { ids: string[]; w?: string }) => {
    if (v.w) dock.style.width = v.w;
    waitDock = v.ids ?? [];
    restoreFloats();
  },
  2,
); // every kind has an id that's the same after a reload (commands, Files and plans too), so all of them stay pinned
