// Light / dark mode (the ☰ menu's row, or System to follow the computer's) and a color scheme for each, picked in
// the Settings panel and saved in your settings file (lib/prefs.ts). The palettes are in styles/schemes.css; this
// module puts the choice on <html data-theme data-scheme>. The inline script in index.html applies the last one seen
// before first paint; keep its defaults in sync.
import { $ } from './dom';
import { command } from './keys';
import { onPrefs, type Prefs, prefs, setPrefs } from './prefs';
import { enhance, segmented } from './select';

export type Mode = 'light' | 'dark';
/** [id in schemes.css, label]. First of each list is the default. */
const SCHEMES: Record<Mode, [string, string][]> = {
  light: [
    ['claude-light', 'Drawa'],
    ['rose-pine-dawn', 'Rosé Pine Dawn'],
    ['catppuccin-latte', 'Catppuccin Latte'],
    ['tokyo-night-day', 'Tokyo Night Day'],
    ['gruvbox-light', 'Gruvbox Light'],
    ['solarized-light', 'Solarized Light'],
    ['github-light', 'GitHub Light'],
  ],
  dark: [
    ['claude-dark', 'Drawa'],
    ['rose-pine', 'Rosé Pine'],
    ['rose-pine-moon', 'Rosé Pine Moon'],
    ['catppuccin-mocha', 'Catppuccin Mocha'],
    ['catppuccin-macchiato', 'Catppuccin Macchiato'],
    ['catppuccin-frappe', 'Catppuccin Frappé'],
    ['tokyo-night', 'Tokyo Night'],
    ['tokyo-night-storm', 'Tokyo Night Storm'],
    ['gruvbox-dark', 'Gruvbox Dark'],
    ['nord', 'Nord'],
    ['kanagawa', 'Kanagawa'],
    ['everforest', 'Everforest'],
  ],
};
/** An option element for a select. */
const option = (value: string, textContent: string) =>
  Object.assign(document.createElement('option'), { value, textContent });
const system = matchMedia('(prefers-color-scheme: dark)');
/** The mode in effect: the picked one, or the computer's while System is picked. */
const mode = (): Mode => {
  const t = prefs().theme;
  return t === 'light' || t === 'dark' ? t : system.matches ? 'dark' : 'light';
};
/** The scheme picked for a mode, or its first when the settings file names one this version doesn't have. */
const scheme = (m: Mode) => {
  const s = m === 'dark' ? prefs().darkScheme : prefs().lightScheme;
  return SCHEMES[m].some(([id]) => id === s) ? s : SCHEMES[m][0][0];
};

/** Is the page dark right now? */
export const isDark = () => mode() === 'dark';
const listeners: (() => void)[] = [];
/** Called after the mode or scheme changes (for things drawn with theme colors baked in). */
export const onTheme = (f: () => void) => listeners.push(f);

/** Run `draw` with the page's colors as they are in `wanted`, then put them back before anything is painted: for a
 *  picture of the other theme. `draw` must finish in one go (nothing awaited). */
export function inTheme<Result>(wanted: Mode, draw: () => Result): Result {
  if (wanted === mode()) return draw();
  const root = document.documentElement,
    { theme, scheme: current } = root.dataset;
  root.classList.add('no-transitions'); // or every button would fade to the other theme and back
  Object.assign(root.dataset, { theme: wanted, scheme: scheme(wanted) });
  try {
    return draw();
  } finally {
    Object.assign(root.dataset, { theme, scheme: current });
    void document.body.offsetHeight; // the old colors settle while transitions are still off
    root.classList.remove('no-transitions');
  }
}

const pick = $<HTMLSelectElement>('#theme-mode');
const pickers: Record<Mode, HTMLSelectElement> = { light: $('#scheme-light'), dark: $('#scheme-dark') };
let shown = ''; // the mode and scheme on the page: only a real change redraws what has colors baked in

/** Put the mode and scheme on <html>, and tell the listeners. */
function apply() {
  const m = mode(),
    s = scheme(m),
    root = document.documentElement;
  root.dataset.theme = m;
  root.dataset.scheme = s;
  pick.value = prefs().theme;
  for (const k of ['light', 'dark'] as Mode[]) pickers[k].value = scheme(k);
  if (shown && shown !== `${m} ${s}`) listeners.forEach(f => f());
  shown = `${m} ${s}`;
}
/** Switch between light and dark mode (leaving System, if it was on). */
export const toggleTheme = () => setPrefs({ theme: isDark() ? 'light' : 'dark' });
command({ label: 'Switch light / dark mode', group: 'Canvas', run: toggleTheme });

pick.replaceChildren(option('system', 'System'), option('light', 'Light'), option('dark', 'Dark'));
pick.onchange = () => setPrefs({ theme: pick.value as Prefs['theme'] });
segmented(pick);
// one scheme picker per mode; picking one also switches to that mode so you see it
for (const m of ['light', 'dark'] as Mode[]) {
  const sel = pickers[m];
  sel.replaceChildren(...SCHEMES[m].map(([id, label]) => option(id, label)));
  sel.onchange = () =>
    setPrefs(m === 'dark' ? { theme: m, darkScheme: sel.value } : { theme: m, lightScheme: sel.value });
  enhance(sel);
}
system.addEventListener('change', apply); // on System: follow the computer when it switches
onPrefs(apply);
apply();
