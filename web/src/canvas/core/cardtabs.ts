// A window inside its card (canvas/core/windows.ts keeps the list): no tab row. The card's count button (session/card/
// wincount.ts) lists them; the one picked shows in place of the chat, under its own tab turned into a slim header:
// ← Chat, its title and tools, ⇱. A window comes in by dragging it onto its card (not onto the message box: that
// references it) or with ⇲ on its own tab; it goes back onto the canvas by dragging that header out, or with ⇱. Its
// card's right-click menu pulls them all in, pops them all out and closes them.
import { asOneUndoStep, recordActions } from '../../lib/actions';
import { iconButton, make } from '../../lib/dom';
import type { WindowsHomeMove } from '../../types/canvas';
import { redraw } from '../graph/graph';
import { onDrop, track } from './drag';
import { bringToFront, place, rect } from './items';
import { menuSection } from './menu';
import { snap } from './placegeom';
import { removeItem } from './select';
import { changed, toWorld, view } from './view';
import {
  agentIn,
  cardOf,
  inside,
  knownCards,
  moveOut,
  onWindowsChange,
  popAllOut,
  popOut,
  pullAllIn,
  pullIn,
  running,
  showTab,
  windowsOf,
} from './windows';

const PULL_IN = '⇲',
  POP_OUT = '⇱';

/** The buttons a window's tab gets for its card: ⇲ in its strip (on the canvas), ← Chat and ⇱ (inside: CSS shows
 *  each only where it applies). Added once, the first time the window is listed. */
function cardButtons(el: HTMLElement) {
  const head = el.querySelector<HTMLElement>(':scope > .win-h'),
    strip = head?.querySelector(':scope > .win-x > span');
  if (!head || !strip || strip.querySelector('.pullbtn')) return;
  const pull = iconButton(PULL_IN, 'Pull into its card', () => pullIn(el, true), 'pullbtn');
  pull.onmousedown = event => event.preventDefault(); // focus stays where it was, as the pin buttons leave it
  strip.prepend(pull);
  const back = make('button', 'backbtn', '← Chat');
  back.type = 'button';
  back.title = 'Back to the conversation';
  back.onclick = () => {
    const card = cardOf(el);
    if (card) showTab(card, undefined);
  };
  head.prepend(back);
  head.append(iconButton(POP_OUT, 'Pop out onto the canvas, beside the card', () => popOut(el), 'outbtn'));
  dragsOut(el, head);
}

/** Dragging the slim header of a window shown inside its card takes it out onto the canvas, following the pointer at
 *  its own size. (On the canvas the tab's own dragging applies: it isn't inside then.) */
function dragsOut(el: HTMLElement, head: HTMLElement) {
  head.addEventListener('pointerdown', event => {
    if (event.button !== 0 || !inside(el) || (event.target as Element).closest('button, [contenteditable]')) return;
    let start: { x: number; y: number } | undefined, action: WindowsHomeMove | undefined;
    track(
      head,
      event,
      (offsetX, offsetY, move) => {
        if (!start) {
          if (Math.hypot(offsetX, offsetY) < 12) return; // a click wobbles a little
          const pointer = toWorld(move.clientX, move.clientY);
          start = { x: pointer.x - 24 - offsetX / view.k, y: pointer.y - 12 - offsetY / view.k };
          action = moveOut([el], [[start.x, start.y]]); // recorded where the drag ends
          bringToFront(el);
        }
        place(el, start.x + offsetX / view.k, start.y + offsetY / view.k);
        redraw();
      },
      () => {
        if (!start) return;
        const at = rect(el);
        place(el, snap(at.x), snap(at.y));
        redraw();
        changed();
        if (action?.ids.length) recordActions({ ...action, spots: [[snap(at.x), snap(at.y)]] });
      },
      { keep: true, late: true },
    );
  });
}
onWindowsChange(() => knownCards().forEach(card => windowsOf(card).forEach(cardButtons)));

// a window dragged onto its own card (anywhere but the message box, which takes references) goes in as a tab
let target: HTMLElement | null = null;
onDrop((el, x, y, final) => {
  const card = cardOf(el),
    under = card && !inside(el) ? document.elementsFromPoint(x, y).find(node => !el.contains(node)) : undefined,
    over = under && !under.closest('.dock') && under.closest('.card') === card ? card : null;
  if (target !== over) {
    target?.classList.remove('pulltarget');
    over?.classList.add('pulltarget');
    target = over;
  }
  if (!final || !over) return !!over;
  over.classList.remove('pulltarget');
  target = null;
  pullIn(el, true);
  return true;
});

/** A card's windows that Close all takes: not a locked one (as a selection delete leaves it), nor a running agent's
 *  (closing it would hide work still going on). */
export const closable = (card: HTMLElement) =>
  windowsOf(card).filter(el => {
    const agent = agentIn(el);
    return !el.dataset.locked && !(agent && running(agent));
  });
/** Close every closable window of the card, the way a selection delete does (a kind that asks first doesn't ask
 *  again for each), as one Undo step. */
export function closeAll(card: HTMLElement) {
  const windows = closable(card);
  if (!windows.length) return;
  asOneUndoStep(() => windows.forEach(removeItem)); // the delete's own "Deleted N items · Undo" toast says it
}

// the card's tab: all of its windows in or out; a window's: into its card or out
menuSection('Windows', els => {
  const el = els.length === 1 ? els[0] : undefined;
  if (!el) return [];
  if (el.dataset.kind === 'session') {
    const all = windowsOf(el);
    return [
      ...(all.some(window => !inside(window)) ? [{ label: 'Pull all in', run: () => pullAllIn(el) }] : []),
      ...(all.some(inside) ? [{ label: 'Pop all out', run: () => popAllOut(el) }] : []),
      ...(closable(el).length ? [{ label: 'Close all its windows', run: () => closeAll(el) }] : []),
    ];
  }
  if (!cardOf(el)) return [];
  return inside(el)
    ? [{ label: 'Pop out onto the canvas', run: () => popOut(el) }]
    : [{ label: 'Pull into its card', run: () => pullIn(el, true) }];
});
