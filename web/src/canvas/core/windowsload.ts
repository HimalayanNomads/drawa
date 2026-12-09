// A card's windows as saved with the layout (key 'windows'): each window's place in its card's order, which ones are
// inside the card and the tab it shows. Windows that show up late (an agent's, when its card's transcript replays)
// are matched when they do. An older layout's flag for keeping new windows inside is ignored.
import { each, persist } from '../../lib/store';
import type { SavedWindows } from '../../types/windows';
import { byIds } from './items';
import { cardOf, enlist, inside, knownCards, moveIn, onSavedClaim, recordFor, shownIn, windowsOf } from './windows';

/** A saved window not on the page yet. */
type Pending = {
  cid: string;
  rank: number;
  inside: boolean;
  shown: boolean;
};

const pending = new Map<string, Pending>();

/** A saved window back on the page: in its card's order again, and inside the card if it was. */
function adopt(card: HTMLElement, el: HTMLElement, saved: Pending) {
  enlist(recordFor(card), el, saved.rank);
  if (saved.inside) moveIn(el, saved.shown);
}
onSavedClaim((card, el) => {
  const saved = el.dataset.id ? pending.get(el.dataset.id) : undefined;
  if (!saved || saved.cid !== card.dataset.id) return false;
  pending.delete(el.dataset.id!);
  adopt(card, el, saved);
  return true;
});

function load(saved: SavedWindows) {
  const found = byIds();
  each(Object.entries(saved ?? {}), ([cid, entry]) => {
    const card = found.get(cid);
    if (!card || card.dataset.kind !== 'session') return; // the card is gone: so is its list
    recordFor(card); // saved even before its windows show up
    const inCard = new Set(entry.inside);
    entry.windows.forEach((id, rank) => {
      const member: Pending = { cid, rank, inside: inCard.has(id), shown: id === entry.shown },
        el = found.get(id);
      if (el) adopt(card, el, member);
      else pending.set(id, member);
    });
  });
}

persist(
  'windows',
  (): SavedWindows => {
    const out: SavedWindows = {},
      ranked = new Map<string, { rank: number; id: string }[]>();
    const add = (cid: string, rank: number, id: string) => {
      if (!ranked.has(cid)) ranked.set(cid, []);
      ranked.get(cid)!.push({ rank, id });
    };
    for (const card of knownCards()) {
      const cid = card.dataset.id!,
        list = windowsOf(card).filter(el => el.dataset.id && cardOf(el) === card);
      list.forEach((el, rank) => add(cid, rank, el.dataset.id!));
      out[cid] = {
        windows: [],
        inside: list.filter(inside).map(el => el.dataset.id!),
        shown: shownIn(card)?.dataset.id,
      };
    }
    // ponytail: a saved window that never comes back stays in the list until its card is gone
    for (const [id, waiting] of pending) {
      if (!out[waiting.cid]) continue;
      add(waiting.cid, 10_000 + waiting.rank, id); // after the ones on the page, in their old order
      if (waiting.inside) out[waiting.cid].inside.push(id);
      if (waiting.shown) out[waiting.cid].shown ??= id;
    }
    for (const [cid, list] of ranked) out[cid].windows = list.sort((a, b) => a.rank - b.rank).map(entry => entry.id);
    for (const cid of Object.keys(out)) if (!out[cid].windows.length) delete out[cid];
    return out;
  },
  load,
  2,
);
