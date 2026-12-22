// Card Content: where the windows and agents a session card makes open. External (the default, and how Drawa always
// placed them): onto the canvas, in the card's lane. Inline: inside the card, as tabs behind its chat, listed in the
// card's count menu, the way you'd pull them in by hand. One choice for every card in Settings › Sessions (your
// settings file), and a card's own from its right-click or count menu (session/card/wincount.ts), which wins and is
// saved with the card (session/card/saved.ts). It decides where a window starts, nothing more: you can still pull it
// in or pop it out, and changing it moves no window that's already open.
import { $, ICON } from '../../lib/dom';
import { onPrefs, prefs, setPrefs } from '../../lib/prefs';
import { segmented } from '../../lib/select';
import { saveSoon } from '../../lib/store';
import { CardContent } from '../../types/windows';
import type { MenuItem } from './menu';

const NAMES: Record<CardContent, string> = { [CardContent.Inline]: 'Inline', [CardContent.External]: 'External' };
const known = (value: unknown): value is CardContent => Object.values(CardContent).includes(value as CardContent);

/** The card's own choice, if it has one (kept on the card as `data-card-content`). */
export const ownCardContent = (card: HTMLElement) => {
  const value = card.dataset.cardContent;
  return known(value) ? value : undefined;
};
/** Where the card's new windows and agents open: its own choice, else the one in Settings. */
export const cardContentOf = (card: HTMLElement) => ownCardContent(card) ?? prefs().cardContent;

/** Give the card its own choice (`value` undefined: follow Settings again). `save` false: a restore setting it back. */
export function setCardContent(card: HTMLElement, value: CardContent | undefined, save = true) {
  if (value && known(value)) card.dataset.cardContent = value;
  else delete card.dataset.cardContent;
  if (save) saveSoon();
}

/** The card's menu rows: follow Settings, or its own Inline or External, the current one checked. */
export function cardContentRows(card: HTMLElement): MenuItem[] {
  const own = ownCardContent(card),
    row = (label: string, value: CardContent | undefined): MenuItem => ({
      label,
      icon: own === value ? ICON.check : undefined,
      run: () => setCardContent(card, value),
    });
  return [
    row(`As in Settings (${NAMES[prefs().cardContent]})`, undefined),
    row('Inline: inside the card', CardContent.Inline),
    row('External: on the canvas', CardContent.External),
  ];
}

/* ---------- Settings › Sessions › Card content ---------- */
const select = $<HTMLSelectElement>('#card-content');
select.replaceChildren(
  ...[CardContent.External, CardContent.Inline].map(value =>
    Object.assign(document.createElement('option'), { value, textContent: NAMES[value] }),
  ),
);
select.onchange = () => setPrefs({ cardContent: known(select.value) ? select.value : CardContent.External });
segmented(select);
onPrefs(() => {
  select.value = prefs().cardContent;
});
select.value = prefs().cardContent;
