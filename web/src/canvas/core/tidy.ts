// Tidy: lay a card and the windows it made back out as its lane (placegeom.ts), only when asked. Which windows are
// its own comes from the graph (graph/graph.ts `lane`: what it made, planned, its agents, Files and commands).
import { toast } from '../../lib/dom';
import { command } from '../../lib/keys';
import { lane, ownerOf, redraw } from '../graph/graph';
import { recordItemMoves } from './itemactions';
import { onCanvas, place, rect } from './items';
import { tidyLane } from './placegeom';
import { selected, selectionAction } from './select';
import { changed } from './view';

/** The card the selection is about: a selected card, else the card of a selected window. */
const cardIn = (els: HTMLElement[]) => els.find(el => el.dataset.kind === 'session') ?? els.map(ownerOf).find(c => !!c);

// Ctrl+K takes focus and the selection may be empty: then Tidy means the card you last worked in, or its window's.
let last: HTMLElement | undefined;
const note = (e: Event) => {
  const w = (e.target as Element | null)?.closest?.<HTMLElement>('[data-kind]');
  const c = w && (w.dataset.kind === 'session' ? w : ownerOf(w));
  if (c) last = c;
};
addEventListener('pointerdown', note, true);
addEventListener('focusin', note, true);

function tidy() {
  const card = cardIn(selected()) ?? (last?.isConnected ? last : undefined);
  if (!card || !onCanvas(card)) return toast('Click a session card, or one of its windows, then tidy its lane.');
  const ws = lane(card).filter(el => !el.dataset.locked);
  const rs = ws.map(rect),
    order = ws.map((_, i) => i).sort((a, b) => rs[a].y - rs[b].y || rs[a].x - rs[b].x); // keeps their order
  const to = tidyLane(
      rect(card),
      order.map(i => rs[i]),
    ),
    from = rect(card);
  if (!card.dataset.locked) place(card, to[0].x, to[0].y);
  order.forEach((i, k) => place(ws[i], to[k + 1].x, to[k + 1].y));
  recordItemMoves([card, ...ws], [from, ...rs]); // one undo step puts the lane back
  redraw();
  changed();
}

command({ label: 'Tidy lane', group: 'Selection', run: tidy });
selectionAction('Tidy', "Line up the card's windows in a column to its right", tidy, els => !!cardIn(els));
