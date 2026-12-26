// Tidy: lay a card and the windows it made back out as its lane (placegeom.ts), only when asked. Which windows are
// its own comes from the graph (graph/graph.ts `lane`: what it made, planned, its agents, Files and commands, the ones
// on the canvas): windows inside the card (canvas/core/windows.ts) aren't in its lane.
import { LUCIDE, toast } from '../../lib/dom';
import { command } from '../../lib/keys';
import { lane, ownerOf, redraw } from '../graph/graph';
import { inkRoom } from '../ink/inksel';
import { recordItemMoves } from './itemactions';
import { onCanvas, place, placed, rect } from './items';
import { laneOrder, tidyLane } from './placegeom';
import { selected, selectionAction } from './select';
import { changed } from './view';

/** The card the selection is about: a selected card, else the card of a selected window. */
const cardIn = (els: HTMLElement[]) =>
  els.find(el => el.dataset.kind === 'session') ?? els.map(ownerOf).find(owner => !!owner);

// Ctrl+K takes focus and the selection may be empty: then Tidy means the card you last worked in, or its window's.
let last: HTMLElement | undefined;
const note = (event: Event) => {
  const item = (event.target as Element | null)?.closest?.<HTMLElement>('[data-kind]');
  const card = item && (item.dataset.kind === 'session' ? item : ownerOf(item));
  if (card) last = card;
};
addEventListener('pointerdown', note, true);
addEventListener('focusin', note, true);

function tidy() {
  const card = cardIn(selected()) ?? (last?.isConnected ? last : undefined);
  if (!card) return toast('Click a session card, or one of its windows, then tidy its lane.');
  tidyCard(card);
}
/** Lay `card`'s lane out again: its canvas windows in a column to its right, in the order they're in now. */
export function tidyCard(card: HTMLElement) {
  if (!onCanvas(card)) return toast('Tidy lays out a card on the canvas, not one pinned or in full view.');
  const windows = lane(card).filter(el => !el.dataset.locked);
  // every read before the first write: one layout
  const mine = new Set([card, ...windows]),
    // a group frame round the card isn't in the way: its members are
    others = placed()
      .filter(el => !mine.has(el) && el.dataset.kind !== 'group')
      .map(rect);
  const from = rect(card),
    rects = windows.map(rect),
    order = laneOrder(rects); // keeps their order
  const to = tidyLane(
    from,
    order.map(index => rects[index]),
    [...others, ...inkRoom(from, undefined, [from, ...rects])], // marks on these windows aren't in the way
    !!card.dataset.locked,
  );
  if (!card.dataset.locked) place(card, to[0].x, to[0].y);
  order.forEach((index, slot) => place(windows[index], to[slot + 1].x, to[slot + 1].y));
  recordItemMoves([card, ...windows], [from, ...rects]); // one undo step puts the lane back
  redraw();
  changed();
}

command({ label: 'Tidy lane', group: 'Selection', run: tidy });
selectionAction('Tidy', "Line up the card's windows in a column to its right", LUCIDE.tidy, tidy, els => !!cardIn(els));
