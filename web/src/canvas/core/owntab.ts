// "Open in its own tab": a window also shown on its own in another browser tab, live, with the whole tab to itself. It
// stays on the canvas too. The other end, in that tab, is onlywindow.ts.
import { onDisk, save } from '../../lib/store';
import { ownerOf } from '../graph/graph';

export const OWN_TAB = 'Open in its own tab';
/** Kinds built from their card's conversation: that tab has to load the card to have the window. */
const FROM_CARD = ['agent', 'plan', 'files', 'run'];

/** Can `el` open in a tab of its own? Not a group: that tab loads only the window and its card (onlywindow.ts
 *  onlyPart()), so a group's members wouldn't be there and it would say the window isn't on the canvas. */
export const ownTabbable = (el: HTMLElement) => !['group', 'shared'].includes(el.dataset.kind!);

/** Items opened in their own tab since this page loaded: a session nobody has typed in yet is otherwise not worth saving
 *  (session/card/saved.ts), and that tab would find nothing to show. */
export const openedAlone = new Set<string>();

/** Show `el` in a browser tab of its own (the one it already has, if it's open). Call it from a click or a key: browsers
 *  block a page opening tabs by itself. The window hears of it (`owntab`), so a card can stop using the microphone here. */
export async function openInOwnTab(el: HTMLElement) {
  openedAlone.add(el.dataset.id!);
  el.dispatchEvent(new Event('owntab'));
  const id = el.dataset.id!,
    kind = el.dataset.kind!,
    card = kind === 'session' ? el : FROM_CARD.includes(kind) ? ownerOf(el) : undefined;
  const query = new URLSearchParams({ only: id });
  if (card) query.set('card', card.dataset.id!);
  const tab = window.open('', `drawa:${id}`); // now, in the click, and empty until there's something for it to read:
  save(); // it loads the saved layout, so what you just did here has to be in it
  await onDisk;
  if (tab) tab.location.href = `/?${query}`;
}
