// The canvas's right-click menu: titled sections of actions, each registered by the module that does them
// (menuSection), so a feature adds its entries without editing this file. A window's tab gets the sections that
// apply to that window (or the selection it's in); the empty canvas gets the ones that need no window.
import { keepOnScreen, make } from '../../lib/dom';
import { keysOf } from '../../lib/keys';
import { only } from '../../lib/only';
import { drawing } from '../ink/ink';
import { selected } from './select';
import { stage, world } from './view';

export interface MenuItem {
  label: string;
  icon?: string; // an svg (ICON from lib/dom.ts, or the toolbar's own)
  keys?: string; // one combo, drawn as key caps: "Shift+F"
  note?: string; // a muted word at the row's end, where keys go (an agent's state)
  run: () => void;
}
/** `els` is what was right-clicked: a window (or the selection it's in), or [] for the empty canvas. Return no
 *  items to leave the section out. */
type Section = { title: string; items: (els: HTMLElement[]) => MenuItem[]; askedOnly: boolean };
const sections: Section[] = [];
/** Add a section. Sections show in registration order (main.ts's import order). `askedOnly`: left out of the
 *  right-click menu, shown only when openMenu names it (a button's own menu, as a card's count opens). */
export const menuSection = (title: string, items: Section['items'], askedOnly = false) =>
  void sections.push({ title, items, askedOnly });

let menu: HTMLElement | null = null,
  opener: HTMLElement | null = null; // the button whose menu this is (the toolbar's ☰), if a button opened it
/** Close the right-click menu; `refocus` hands focus back to the button that opened it. */
const closeMenu = (refocus = false) => {
  menu?.remove();
  menu = null;
  opener?.setAttribute('aria-expanded', 'false');
  if (refocus) opener?.focus();
  opener = null;
};
addEventListener(
  'pointerdown',
  e => {
    // its own button closes it with its click, not here (or the click would open it again)
    if (menu && !menu.contains(e.target as Node) && !opener?.contains(e.target as Node)) closeMenu();
  },
  true,
);
addEventListener('wheel', () => closeMenu(), { passive: true });
addEventListener('blur', () => closeMenu());

/** One action's row in the right-click menu: its icon, label and keys. */
function menuRow(it: MenuItem) {
  const b = make('button', 'xsel-item ctx-item');
  b.setAttribute('role', 'menuitem');
  b.tabIndex = -1;
  const ic = b.appendChild(make('span', 'ctx-icon'));
  if (it.icon) ic.innerHTML = it.icon;
  b.append(make('span', 'xsel-text', it.label));
  if (it.keys || it.note) {
    const k = b.appendChild(make('span', 'ctx-keys'));
    if (it.note) k.append(make('span', 'ctx-note', it.note));
    if (it.keys) for (const key of keysOf(it.keys)) k.append(make('kbd', '', key));
  }
  b.onclick = () => {
    closeMenu();
    it.run();
  };
  return b;
}

/** Open the menu at a screen point; `only` limits it to those sections (the selection bar's Layer button, a card's
 *  count), their titles shown only when there's more than one. `button`: the button it belongs to, which toggles it
 *  (aria-expanded) and gets the focus back when Esc closes it. */
export function openMenu(els: HTMLElement[], x: number, y: number, only?: string[], button?: HTMLElement) {
  const again = button && opener === button;
  closeMenu();
  if (again) return;
  const m = make('div', 'xsel-menu ctx-menu');
  m.setAttribute('role', 'menu');
  for (const s of sections) {
    if (only ? !only.includes(s.title) : s.askedOnly) continue;
    const list = s.items(els);
    if (!list.length) continue;
    const id = `ctx-${s.title.toLowerCase().replace(/\W+/g, '-')}`;
    const group = m.appendChild(make('div', 'ctx-group'));
    group.setAttribute('role', 'group');
    // a section titled '' has no header (the ☰ menu's own rows, above its titled Canvas choices)
    if (s.title && (!only || only.length > 1)) {
      group.setAttribute('aria-labelledby', id);
      group.append(Object.assign(make('div', 'ctx-head', s.title), { id }));
    }
    group.append(...list.map(menuRow));
  }
  if (!m.childElementCount) return;
  menu = document.body.appendChild(m);
  opener = button ?? null;
  opener?.setAttribute('aria-expanded', 'true');
  m.addEventListener('keydown', keys);
  keepOnScreen(m, x, y);
  m.tabIndex = -1;
  m.focus(); // the menu, not its first row: nothing looks picked until the arrows or the pointer pick it
}

/** The right-click menu's keys. */
// arrows move through the rows (headers are skipped: they aren't buttons), Home/End jump, Esc closes
function keys(e: KeyboardEvent) {
  const rows = [...menu!.querySelectorAll<HTMLElement>('button')],
    i = rows.indexOf(document.activeElement as HTMLElement);
  const to =
    e.key === 'ArrowDown'
      ? (i + 1) % rows.length
      : e.key === 'ArrowUp'
        ? (i <= 0 ? rows.length : i) - 1
        : e.key === 'Home'
          ? 0
          : e.key === 'End'
            ? rows.length - 1
            : -1;
  if (e.key === 'Escape' || e.key === 'Tab') {
    e.preventDefault();
    closeMenu(true);
  } else if (to >= 0) {
    e.preventDefault();
    rows[to].focus();
  }
  e.stopPropagation(); // the menu has the keyboard: these aren't canvas shortcuts
}

/** What a window's menu acts on: the window, or the selection it's in. */
const selectionWith = (el: HTMLElement) => (selected().includes(el) ? selected() : [el]);
// a tab's own menu button, on touch screens (canvas/core/window.ts)
document.addEventListener('windowmenu', e => {
  const button = (e as CustomEvent<HTMLElement>).detail,
    at = button.getBoundingClientRect();
  openMenu(selectionWith(e.target as HTMLElement), at.left, at.bottom + 4, undefined, button);
});

document.addEventListener('contextmenu', e => {
  if (only) return; // its rows act on the canvas
  const t = e.target as Element;
  const tab = t.closest('.win-h'),
    el = tab?.parentElement;
  if (el?.classList.contains('item')) {
    e.preventDefault();
    return openMenu(selectionWith(el), e.clientX, e.clientY);
  }
  // the empty canvas (not a window's body, which keeps the browser's menu for copying text)
  if (drawing || !stage.contains(t) || (t !== stage && t !== world && t.closest('.item'))) return;
  e.preventDefault();
  openMenu([], e.clientX, e.clientY);
});
