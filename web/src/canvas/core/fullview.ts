// Full view: any window can be lifted out to fill the screen (its tab's ⤢ button), still live: a session keeps
// streaming and takes typing. Esc or the same button puts it back exactly where it was (canvas or sidebar).

import type { PanzoomObject } from '@panzoom/panzoom';
import { $, focusedIn, make, phone } from '../../lib/dom';
import { command } from '../../lib/keys';
import { only } from '../../lib/only';
import { redraw } from '../graph/graph';
import { drawing } from '../ink/ink';
import { setToggle } from './dock';
import { holder } from './items';
import { changed, onChange, stage, view } from './view';
import { collapse, expand, focusInput, titleOf } from './window';

// inside the stage, just under the pen's capture layer: Draw mode works on a window in full view too
const layer = holder(stage.insertBefore(make('div', 'fullview'), $('#ink-capture')));
layer.hidden = true;
layer.setAttribute('role', 'dialog');
layer.setAttribute('aria-modal', 'false');
// clicking the dimmed margin around the window closes it
layer.addEventListener('pointerdown', e => {
  if (e.target === layer) exitFull();
});

let open: { el: HTMLElement; spot: Comment; min: boolean } | undefined;

/** Is this window in full view? */
export const isFull = (el: HTMLElement) => open?.el === el;
/** Is any window in full view? */
export const anyFull = () => !!open;
// the window in full view was closed (its ×): take the dimmed layer down with it
onChange(() => {
  if (open && !open.el.isConnected) exitFull();
});

/** Lift a window out to fill the screen, or put it back if it's already there (one at a time). */
export function toggleFull(el: HTMLElement) {
  if (open?.el === el) return exitFull();
  exitFull(); // one at a time
  const had = focusedIn(el); // typing in it (a file being edited, a note): keep typing in full view
  const spot = document.createComment('full view'); // holds its place (canvas or sidebar) while it's lifted out
  const min = el.classList.contains('min');
  el.replaceWith(spot);
  expand(el); // a full view of a tab alone is pointless (collapsed again on the way back)
  el.classList.add('full');
  layer.append(el);
  layer.hidden = false;
  layer.setAttribute('aria-label', titleOf(el));
  document.body.classList.add('has-full'); // the minimap and hint step aside (panels.css)
  open = { el, spot, min };
  sync(el);
  if (had) had.focus({ preventScroll: true });
  else if (!phone.matches) focusInput(el); // (there it would bring up the keyboard over what you came to read)
  redraw();
  zoomable(el);
}

// On a phone, windows wide enough for a computer are drawn too small to read or press: a tap on one, wherever it
// lands, opens it in full view.
const READABLE = 0.6;
stage.addEventListener(
  'click',
  e => {
    const el = (e.target as Element).closest<HTMLElement>('#world .item.win');
    if (!el || !phone.matches || drawing || view.k >= READABLE) return;
    e.preventDefault();
    e.stopPropagation();
    toggleFull(el);
  },
  true,
);

// A picture in full view (image, diagram, a previewed picture: anything drawn in a fitted inkBox) zooms with
// the wheel or a pinch and pans by dragging. The transform is on the ink box itself, so its strokes zoom with it and
// Draw mode places new ones from its on-screen rect (ink.ts placeAt): they land on the same spot at any zoom.
// ponytail: a pen's width is screen px at the moment of drawing, so strokes drawn zoomed in look thinner zoomed out.
let pz: PanzoomObject | undefined, pzBox: HTMLElement | undefined;
/** Let a picture or diagram in full view be zoomed and panned (Panzoom, loaded on first use). */
function zoomable(el: HTMLElement) {
  const box = el.querySelector<HTMLElement>('[data-ink-fit]');
  if (!box) return;
  import('@panzoom/panzoom').then(({ default: Panzoom }) => {
    // loaded on first use, as the zoom dialog does
    if (open?.el !== el || pz) return;
    pzBox = box;
    pz = Panzoom(box, { maxScale: 12, minScale: 1, step: 0.35, cursor: 'grab', animate: false });
  }, console.error);
}
/** Stop zooming in full view and clear the styles Panzoom left behind. */
function unzoom() {
  pz?.destroy();
  // destroy() only unbinds: clear the styles Panzoom set, or the body keeps touch-action:none and overflow:hidden
  if (pzBox)
    pzBox.style.transform =
      pzBox.style.cursor =
      pzBox.style.touchAction =
      pzBox.style.userSelect =
      pzBox.style.transformOrigin =
      pzBox.style.transition =
        '';
  const p = pzBox?.parentElement;
  if (p) p.style.overflow = p.style.userSelect = p.style.touchAction = '';
  pz = pzBox = undefined;
}
// capture phase: Draw mode's layer sits on top, and the wheel should zoom the picture under it, not pan the canvas
stage.addEventListener(
  'wheel',
  e => {
    const r = pz && pzBox!.parentElement!.getBoundingClientRect();
    if (!r || e.clientX < r.left || e.clientX > r.right || e.clientY < r.top || e.clientY > r.bottom) return;
    e.stopPropagation();
    pz!.zoomWithWheel(e);
  },
  { capture: true, passive: false },
);

/** Is a picture in full view, which + - 0 zoom? */
export const pictureZoomed = () => !!pz;
// + - 0 zoom the picture in full view, by what the key types (+ is Shift+= on many layouts)
const ZOOM: Record<string, (z: PanzoomObject) => unknown> = {
  '+': z => z.zoomIn(),
  '=': z => z.zoomIn(),
  '-': z => z.zoomOut(),
  '0': z => z.reset(),
};
command({
  label: 'Zoom the picture in full view in, out, back',
  group: 'Windows',
  alone: true,
  keys: ['[Shift]++', '=', '-', '0'],
  when: pictureZoomed,
  key: e => void ZOOM[e.key]?.(pz!),
});

/** `keys`: left from the keyboard, so focus goes back to ⤢ (a mouse exit leaves focus alone, or the tab's buttons stay shown) */
export function exitFull(keys = false) {
  if (!open || (only && open.el.isConnected)) return; // a tab showing one window has nowhere to put it back
  const { el, spot, min } = open;
  open = undefined;
  unzoom();
  layer.hidden = true;
  document.body.classList.remove('has-full');
  if (!el.isConnected) {
    spot.remove();
    return;
  } // closed while in full view: it stays closed
  el.classList.remove('full');
  const had = focusedIn(el);
  spot.replaceWith(el);
  if (min) collapse(el);
  sync(el);
  redraw();
  changed();
  if (!keys) return had?.focus({ preventScroll: true }); // left with the mouse while typing: carry on typing
  // .refocus shows the tab and ⤢ just long enough to take focus (window.css), then :focus-within keeps them shown
  el.classList.add('refocus');
  el.querySelector<HTMLElement>(':scope > .win-h .fullbtn')?.focus();
  el.classList.remove('refocus');
}

/** Make a window's full view button say what it does now. */
export const syncFull = (el: HTMLElement) =>
  setToggle(el, 'fullbtn', isFull(el), 'Back to its place (Esc)', 'Full view (Shift+F)');
const sync = syncFull;

// Esc leaves full view, unless it's backing out of something inside first (a menu, a field, Draw mode: Esc goes one
// layer at a time, and whichever handler takes it calls preventDefault)
command({
  label: 'Leave full view',
  group: 'Windows',
  keys: ['Escape'],
  when: () => !!open && !drawing && !document.querySelector('.xsel-menu, .cmds:not([hidden])'),
  key: () => exitFull(true),
});
