// The Settings panel (a row in the toolbar's ☰ menu): tabs for appearance and fonts, editor, terminal, sessions and help.
// Each setting's module fills in its own controls (theme, uimode, symbols, fonts, sendkey, completion, tour); this one
// opens and closes the panel.
import './completion';
import { $ } from './dom';
import { command } from './keys';

const panel = $('#settings'),
  btn = $('#btn-menu'); // what opens it, and gets the focus back when Esc closes it
const listeners: (() => void)[] = [];
/** Called each time the Settings panel opens (a control that asks the server, refreshed then). */
export const onSettingsOpen = (f: () => void) => void listeners.push(f);
/** Open or close the Settings panel. */
export const setSettingsOpen = (open: boolean) => {
  const opening = open && panel.hidden;
  panel.hidden = !open;
  if (opening) listeners.forEach(f => f());
};
command({ label: 'Settings: theme, interface, fonts', group: 'Canvas', run: () => setSettingsOpen(true) });

// Its tabs: one section at a time, so the panel fits without scrolling. The last one picked opens next time (per
// browser, like the fonts).
const TAB_KEY = 'drawa:settings-tab',
  tabs = [...panel.querySelectorAll<HTMLElement>('[role=tab]')];
/** Show one tab's section; `focus` moves the keyboard to its tab (arrow keys). */
function showTab(tab: HTMLElement, focus = false) {
  for (const each of tabs) {
    const on = each === tab;
    each.setAttribute('aria-selected', String(on));
    each.tabIndex = on ? 0 : -1;
    $(`#${each.getAttribute('aria-controls')}`).hidden = !on;
  }
  localStorage.setItem(TAB_KEY, tab.id);
  if (focus) tab.focus();
}
/** Open Settings at one of its tabs, by the name in its id (`set-tab-voice`: "voice"). */
export function openSettings(name: string) {
  const tab = tabs.find(each => each.id === `set-tab-${name}`);
  if (tab) showTab(tab);
  setSettingsOpen(true);
}
for (const tab of tabs) {
  tab.onclick = () => showTab(tab);
  // arrows step through the tabs and wrap, Home/End jump (the tablist pattern)
  tab.onkeydown = e => {
    const index = tabs.indexOf(tab),
      to = { ArrowRight: index + 1, ArrowLeft: index - 1, Home: 0, End: tabs.length - 1 }[e.key];
    if (to === undefined) return;
    e.preventDefault();
    showTab(tabs[(to + tabs.length) % tabs.length], true);
  };
  command({
    label: `Settings: ${tab.textContent}`,
    group: 'Canvas',
    run: () => openSettings(tab.id.replace('set-tab-', '')),
  });
}
showTab(tabs.find(tab => tab.id === localStorage.getItem(TAB_KEY)) ?? tabs[0]);
addEventListener('pointerdown', e => {
  // the ☰ menu (an .xsel-menu, as a select's list is) opens it, so a press there doesn't close it first
  if (!panel.hidden && !(e.target as Element).closest('#settings, .xsel-menu')) setSettingsOpen(false);
});
command({
  label: 'Close Settings',
  group: 'Canvas',
  alone: true,
  keys: ['Escape'],
  when: () => !panel.hidden,
  key: () => {
    setSettingsOpen(false);
    btn.focus();
  },
});
