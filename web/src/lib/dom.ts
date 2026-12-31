// Small DOM helpers and the page's fixed elements.

export const $ = <T extends Element = HTMLElement>(sel: string) => document.querySelector(sel) as T;

/** A new element with an optional class and text. Buttons are type=button, so none submits a form by accident. */
export function make<K extends keyof HTMLElementTagNameMap>(tag: K, cls?: string, text?: string | null) {
  const e = document.createElement(tag);
  if (e instanceof HTMLButtonElement) e.type = 'button'; // never a form's submit button by accident
  if (cls) e.className = cls;
  if (text != null) e.textContent = text;
  return e;
}

/** Drawa's one icon family, "Rounded": a 24px grid, round caps and joins, corners of radius 3; the stroke
 *  (2.25) comes from base.css. */
const icon = (d: string) => `<svg viewBox="0 0 24 24">${d}</svg>`;
/** Small icons for window and card buttons. */
export const ICON = {
  x: icon('<path d="M6.5 6.5l11 11M17.5 6.5l-11 11"/>'),
  trash: icon(
    '<path d="M4 6.5h16"/><path d="M9 6.5V5a1.5 1.5 0 0 1 1.5-1.5h3A1.5 1.5 0 0 1 15 5v1.5"/><path d="M6 6.5l.85 11.2a3 3 0 0 0 2.99 2.8h4.32a3 3 0 0 0 2.99-2.8L18 6.5"/>',
  ), // a bin: removes something for good
  ungroup: icon(
    '<rect x="3.5" y="3.5" width="9.5" height="8" rx="2.5"/><rect x="11" y="12.5" width="9.5" height="8" rx="2.5"/>',
  ), // two boxes apart
  plus: icon('<path d="M12 4.75v14.5M4.75 12h14.5"/>'),
  up: icon('<path d="M12 19.5V5M6 11l6-6 6 6"/>'),
  stop: icon('<rect x="6" y="6" width="12" height="12" rx="2.5" fill="currentColor" stroke="none"/>'),
  mic: icon('<rect x="9" y="3.5" width="6" height="11" rx="3"/><path d="M5.5 11.5a6.5 6.5 0 0 0 13 0M12 18v2.5"/>'), // voice typing
  voice: icon('<path d="M4 10v4M8 7v10M12 4v16M16 7v10M20 10v4"/>'), // voice mode: talk, hear the reply
  expand: icon('<path d="M14 4h6v6M10 20H4v-6M20 4l-6.5 6.5M4 20l6.5-6.5"/>'),
  pencil: icon(
    '<path d="M4.5 19.5L6.27 14.19L16.16 4.3A2.5 2.5 0 0 1 19.7 7.84L9.81 17.73Z"/><path d="M6.27 14.19L9.81 17.73M13.34 7.12L16.88 10.66"/>',
  ),
  pin: icon('<path d="M9 3.5h6M10 3.5V9l-3.5 4h11L14 9V3.5M12 13v7.5"/>'),
  copy: icon(
    '<rect x="8" y="8" width="12.5" height="12.5" rx="3"/><path d="M16 8V6.5A3 3 0 0 0 13 3.5H6.5a3 3 0 0 0-3 3V13a3 3 0 0 0 3 3H8"/>',
  ),
  check: icon('<path d="M5 12.5l4.25 4.25L19 7"/>'),
  download: icon('<path d="M12 4v11M7 10.5l5 5 5-5M5 20h14"/>'),
  crop: icon('<path d="M7 3.5V15a2 2 0 0 0 2 2h11.5M3.5 7H15a2 2 0 0 1 2 2v11.5"/>'),
  float: icon(
    '<rect x="3.5" y="5" width="17" height="14" rx="3"/><rect x="11.5" y="11" width="6" height="5" rx="1.25" fill="currentColor" stroke="none"/>',
  ),
  full: icon(
    '<path d="M4 9V7a3 3 0 0 1 3-3h2M15 4h2a3 3 0 0 1 3 3v2M20 15v2a3 3 0 0 1-3 3h-2M9 20H7a3 3 0 0 1-3-3v-2"/>',
  ),
  ownTab: icon(
    '<path d="M14 4h6v6M20 4l-8.5 8.5"/><path d="M18.5 14v3a3 3 0 0 1-3 3H7a3 3 0 0 1-3-3V8.5a3 3 0 0 1 3-3h3"/>',
  ), // out of the frame: a browser tab of its own
  collapse: icon('<path d="M6 12h12"/>'),
  reload: icon('<path d="M19.5 12a7.5 7.5 0 1 1-2.2-5.3"/><path d="M18.25 3.5v4h-4"/>'),
  undo: icon('<path d="M9 14.5L4.5 10 9 5.5"/><path d="M4.5 10H15a4.5 4.5 0 0 1 0 9h-3"/>'), // takes back what a turn changed
  open: icon('<path d="M6.5 9.5l5.5 5.5 5.5-5.5"/>'),
  more: icon('<path d="M6 12h.01M12 12h.01M18 12h.01"/>'),
  /** A window's menu, and a phone's session settings. */
  windowMenu: icon('<path d="M12 6h.01M12 12h.01M12 18h.01"/>'),
  file: icon(
    '<path d="M13.5 3.5H8a3 3 0 0 0-3 3v11a3 3 0 0 0 3 3h8a3 3 0 0 0 3-3V9Z"/><path d="M13.5 3.5V7.5A1.5 1.5 0 0 0 15 9h4"/><path d="M8.5 13h7M8.5 16.5h4"/>',
  ), // open a file in its window
  grip: icon(
    '<g fill="currentColor" stroke="none"><circle cx="9" cy="6" r="1.6"/><circle cx="15" cy="6" r="1.6"/><circle cx="9" cy="12" r="1.6"/><circle cx="15" cy="12" r="1.6"/><circle cx="9" cy="18" r="1.6"/><circle cx="15" cy="18" r="1.6"/></g>',
  ),
};

/** The toolbar's icons, for controls that name the same things its buttons do; the islands' own buttons and the
 *  drawing bar carry theirs in index.html. */
export const LUCIDE = {
  canvasDots: icon(
    '<rect x="3.5" y="3.5" width="17" height="17" rx="3"/><path d="M8 8h.01M12 8h.01M16 8h.01M8 12h.01M12 12h.01M16 12h.01M8 16h.01M12 16h.01M16 16h.01"/>',
  ),
  canvasGrid: icon(
    '<rect x="3.5" y="3.5" width="17" height="17" rx="3"/><path d="M3.5 9.25h17M3.5 14.75h17M9.25 3.5v17M14.75 3.5v17"/>',
  ),
  canvasPlain: icon('<rect x="3.5" y="3.5" width="17" height="17" rx="3"/>'),
  archive: icon(
    '<rect x="3.5" y="4.5" width="17" height="5" rx="1.75"/><path d="M5 9.5V17a3 3 0 0 0 3 3h8a3 3 0 0 0 3-3V9.5"/><path d="M10 13.5h4"/>',
  ), // a box with a lid: put a session away
  back: icon('<path d="M8.5 5L4 9.5 8.5 14"/><path d="M4 9.5h10a5.5 5.5 0 0 1 0 11h-3"/>'),
  windows: icon(
    '<path d="M8.5 6.5a3 3 0 0 1 3-3h6a3 3 0 0 1 3 3v6a3 3 0 0 1-3 3"/><rect x="3.5" y="10" width="10.5" height="10.5" rx="3"/>',
  ), // two windows; the toolbar's Sessions button adds the agent's eyes
  users: icon(
    '<circle cx="9" cy="8.5" r="3.25"/><path d="M3.5 19.5a5.5 5.5 0 0 1 11 0"/><path d="M15.25 5.5a3.25 3.25 0 0 1 0 6"/><path d="M17.5 14.25a5.5 5.5 0 0 1 3 5.25"/>',
  ), // two people: Multiplayer
  bot: icon('<rect x="4" y="8" width="16" height="12" rx="3.5"/><path d="M12 8V4.5M9 13.25v1.5M15 13.25v1.5"/>'),
  tip: icon(
    '<path d="M9.25 17v-1.4c0-1.1-.6-2-1.4-2.8a6.25 6.25 0 1 1 8.3 0c-.8.8-1.4 1.7-1.4 2.8V17Z"/><path d="M10.25 20.5h3.5"/>',
  ), // a lightbulb: the launch tip
  next: icon('<path d="M9.5 6l6 6-6 6"/>'),
  history: icon(
    '<path d="M5 13a7.25 7.25 0 1 0 1.55-5.5"/><path d="M5.25 4.25V8.5H9.5"/><path d="M12 8.5v4l2.75 1.5"/>',
  ),
  files: icon(
    '<path d="M13.5 3.5H8a3 3 0 0 0-3 3v11a3 3 0 0 0 3 3h8a3 3 0 0 0 3-3V9Z"/><path d="M13.5 3.5V7.5A1.5 1.5 0 0 0 15 9h4"/><path d="M8.5 13h7M8.5 16.5h4"/>',
  ),
  sun: icon(
    '<circle cx="12" cy="12" r="3.75"/><path d="M12 3.5v2M12 18.5v2M3.5 12h2M18.5 12h2M6 6l1.4 1.4M16.6 16.6L18 18M6 18l1.4-1.4M16.6 7.4L18 6"/>',
  ),
  moon: icon('<path d="M19.5 14.25A7.75 7.75 0 1 1 9.75 4.5a6.25 6.25 0 0 0 9.75 9.75Z"/>'),
  settings: icon(
    '<path d="M4 7.5h8.75M17.25 7.5H20M4 16.5h2.75M11.25 16.5H20"/><circle cx="15" cy="7.5" r="2.25"/><circle cx="9" cy="16.5" r="2.25"/>',
  ),
  help: icon(
    '<circle cx="12" cy="12" r="8.5"/><path d="M9.5 9.75a2.5 2.5 0 1 1 3.6 2.25c-.65.3-1.1.9-1.1 1.6v.4M12 16.75v.01"/>',
  ),
  note: icon(
    '<path d="M4 7a3 3 0 0 1 3-3h10a3 3 0 0 1 3 3v6.5L13.5 20H7a3 3 0 0 1-3-3Z"/><path d="M20 13.5h-4a2.5 2.5 0 0 0-2.5 2.5v4"/>',
  ),
  check: icon('<path d="M5 12.5l4.25 4.25L19 7"/>'),
  pencil: icon(
    '<path d="M4.5 19.5L6.27 14.19L16.16 4.3A2.5 2.5 0 0 1 19.7 7.84L9.81 17.73Z"/><path d="M6.27 14.19L9.81 17.73M13.34 7.12L16.88 10.66"/>',
  ),
  x: icon('<path d="M6.5 6.5l11 11M17.5 6.5l-11 11"/>'),
  tidy: icon(
    '<rect x="3.5" y="3.5" width="6" height="17" rx="2.5"/><rect x="13" y="3.5" width="7.5" height="6.5" rx="2"/><rect x="13" y="14" width="7.5" height="6.5" rx="2"/>',
  ), // a lane: one tall window beside two small ones
  group: icon(
    '<path d="M4 8V7a3 3 0 0 1 3-3h1M16 4h1a3 3 0 0 1 3 3v1M20 16v1a3 3 0 0 1-3 3h-1M8 20H7a3 3 0 0 1-3-3v-1"/><rect x="8.5" y="8.5" width="7" height="7" rx="1.75"/>',
  ),
  ungroup: icon(
    '<rect x="3.5" y="3.5" width="9.5" height="8" rx="2.5"/><rect x="11" y="12.5" width="9.5" height="8" rx="2.5"/>',
  ), // two boxes apart
  layers: icon(
    '<path d="M12 3.75L20.25 8 12 12.25 3.75 8Z"/><path d="M3.75 12.25L12 16.5l8.25-4.25M3.75 16.25L12 20.5l8.25-4.25"/>',
  ),
  trash: icon(
    '<path d="M4 6.5h16"/><path d="M9 6.5V5a1.5 1.5 0 0 1 1.5-1.5h3A1.5 1.5 0 0 1 15 5v1.5"/><path d="M6 6.5l.85 11.2a3 3 0 0 0 2.99 2.8h4.32a3 3 0 0 0 2.99-2.8L18 6.5"/>',
  ), // a bin: removes something for good
  pullIn: icon('<rect x="3.5" y="3.5" width="17" height="17" rx="3"/><path d="M16 8l-7 7M9 10v5h5"/>'), // into its card
  popOut: icon(
    '<path d="M10.5 4H7a3 3 0 0 0-3 3v10a3 3 0 0 0 3 3h10a3 3 0 0 0 3-3v-3.5"/><path d="M12 12l8-8M14.5 4H20v5.5"/>',
  ), // onto the canvas
  arrowUp: icon('<path d="M12 19.5V5M6 11l6-6 6 6"/>'),
  ban: icon('<circle cx="12" cy="12" r="8.5"/><path d="M6 6l12 12"/>'), // stopped, not failed
  circleX: icon('<circle cx="12" cy="12" r="8.5"/><path d="M9 9l6 6M15 9l-6 6"/>'),
  pr: icon(
    '<circle cx="6.5" cy="6" r="2.5"/><circle cx="17.5" cy="18" r="2.5"/><path d="M6.5 8.5v12"/><path d="M17.5 15.5v-6a3 3 0 0 0-3-3H12"/><path d="M14 4.5l-2 2 2 2"/>',
  ),
};

/** Save `blob` as a file named `name` (characters file systems refuse become dashes). */
export function saveFile(blob: Blob, name: string) {
  const a = make('a');
  a.href = URL.createObjectURL(blob);
  a.download = name.replace(/[\\/:*?"<>|]+/g, '-').trim() || 'download';
  a.click();
  setTimeout(() => URL.revokeObjectURL(a.href), 60000); // some browsers start a big download late
}

/** A v4 UUID. `crypto.randomUUID()` only works in secure contexts (https, or localhost) — this app is also
 *  opened over plain http from another device's browser on the network, where `getRandomValues` still works. */
export function uuid() {
  const b = crypto.getRandomValues(new Uint8Array(16));
  b[6] = (b[6] & 0x0f) | 0x40;
  b[8] = (b[8] & 0x3f) | 0x80;
  const h = [...b].map(x => x.toString(16).padStart(2, '0'));
  return `${h[0]}${h[1]}${h[2]}${h[3]}-${h[4]}${h[5]}-${h[6]}${h[7]}-${h[8]}${h[9]}-${h.slice(10).join('')}`;
}

/** At most `max` characters, saying so at the end. The result stays within `max`, so clipping it again changes nothing. */
export const truncate = (text: string, max: number, note = '\n… (truncated)') =>
  text.length > max ? text.slice(0, max - note.length) + note : text;

/** What a Markdown text is called where only a line fits (a list row, Ctrl+K): its first heading without the #s,
 *  else its first line, cut to `max` characters. */
export function headline(text: string, max = 60) {
  const line = (/^#{1,6}\s+(.+)$/m.exec(text)?.[1] ?? text.split('\n').find(row => row.trim()) ?? '').trim();
  return line.length > max ? `${line.slice(0, max - 1).trimEnd()}…` : line;
}

/** Elements you type into: keys there aren't shortcuts, and pasting there isn't the canvas's. */
export const EDITABLE = 'input, textarea, select, [contenteditable="plaintext-only"], [contenteditable="true"]';
/** Put a fixed-position element at (x, y), moved just enough to stay on screen (`top`: the lowest top allowed). */
export function keepOnScreen(el: HTMLElement, x: number, y: number, top = 8) {
  el.style.left = `${Math.max(8, Math.min(innerWidth - el.offsetWidth - 8, x))}px`;
  el.style.top = `${Math.max(top, Math.min(innerHeight - el.offsetHeight - 8, y))}px`;
}
/** The nearest `sel` at a screen point, looking through everything stacked there (overlays included). */
export const closestAt = <T extends Element = HTMLElement>(x: number, y: number, sel: string) =>
  document
    .elementsFromPoint(x, y)
    .map(el => el.closest<T>(sel))
    .find(Boolean) ?? null;
/** Is this event target a field being typed in? */
export const typing = (t: EventTarget | null) => t instanceof Element && !!t.closest(EDITABLE);
/** May a single-key shortcut run: not while typing, not while a dialog is open. */
export const shortcutOk = (e: KeyboardEvent) => !typing(e.target) && !document.querySelector('dialog[open]');
/** What has focus inside `el` (not `el` itself), if anything. Moving an element in the page takes focus away, so
 *  whatever moves a window (full view, pinning, sticking to the screen) hands it back to this afterwards. */
export const focusedIn = (el: HTMLElement) =>
  el.contains(document.activeElement) && document.activeElement !== el ? (document.activeElement as HTMLElement) : null;

/** A square icon button; the click doesn't reach the window under it (no drag, no focus steal). */
/** A toggle or segmented-tab button's state: .on for the eye, aria-pressed for a screen reader. */
export const pressed = (b: Element, on: boolean) => {
  b.classList.toggle('on', on);
  b.setAttribute('aria-pressed', String(on));
};

/** A button showing only an icon, named by `label` (its tooltip and accessible name); its click doesn't reach the
 *  window under it. */
export function iconButton(icon: string, label: string, onClick: () => void, cls = '') {
  const b = make('button', `icon${cls ? ` ${cls}` : ''}`);
  b.innerHTML = icon;
  b.title = label;
  b.setAttribute('aria-label', label);
  b.onclick = e => {
    e.stopPropagation();
    onClick();
  };
  return b;
}

/** Copies `text()` to the clipboard; the icon turns into a check for a moment to confirm. */
export function copyButton(text: () => string, label = 'Copy') {
  const flash = (ok: boolean, why = 'Copy failed (the browser blocked the clipboard)') => {
    b.innerHTML = ok ? ICON.check : ICON.x;
    b.classList.add(ok ? 'on' : 'failed');
    b.dataset.tip = ok ? label : why;
    setTimeout(() => {
      b.innerHTML = ICON.copy;
      b.classList.remove('on', 'failed');
      b.dataset.tip = label;
    }, 1600);
  };
  const b = iconButton(
    ICON.copy,
    label,
    () => {
      const t = text();
      // nothing yet (no result, an image or binary file): keep the user's clipboard rather than empty it
      if (!t) return flash(false, 'Nothing to copy yet');
      copyText(t).then(flash);
    },
    'copybtn',
  );
  return b;
}

/** Put text on the system clipboard; resolves whether it landed. Pages outside a secure context (`--net`'s plain
 *  http on a LAN address) have no `navigator.clipboard`, so there it goes through a hidden textarea and the older
 *  copy command, which browsers still allow right after a click or key. */
export async function copyText(text: string) {
  if (window.isSecureContext && navigator.clipboard?.writeText)
    return navigator.clipboard.writeText(text).then(
      () => true,
      () => false,
    );
  const focused = document.activeElement as HTMLElement | null,
    area = document.body.appendChild(make('textarea'));
  area.value = text;
  area.readOnly = true; // phones don't flash the keyboard for it
  area.style.cssText = 'position:fixed;top:0;left:0;opacity:0;pointer-events:none';
  area.select();
  let copied = false;
  try {
    copied = document.execCommand('copy');
  } catch {
    /* refused: copied stays false */
  }
  area.remove();
  focused?.focus({ preventScroll: true }); // a terminal keeps its keyboard
  return copied;
}

/** A text button (.btn), optionally with a modifier class like primary. */
export function button(label: string, cls: string, onClick: () => void) {
  const b = make('button', `btn${cls ? ` ${cls}` : ''}`, label);
  b.onclick = onClick;
  return b;
}

/** The folder Claude works in, set once at boot from the server. */
export const project = { root: '', name: '' };
/** A path relative to the project folder (unchanged when it's outside it). */
export const relPath = (p: string) => (p?.startsWith(`${project.root}/`) ? p.slice(project.root.length + 1) : p);

/** "5m ago", "3d ago", or the date once it's two months old. `t`: unix seconds, or an ISO date ('' gives ''). */
export const ago = (t: number | string) => {
  if (typeof t === 'string') {
    if (!t) return '';
    t = Date.parse(t) / 1000;
  }
  const s = Date.now() / 1000 - t;
  return s < 60
    ? 'just now'
    : s < 3600
      ? `${(s / 60) | 0}m ago`
      : s < 86400
        ? `${(s / 3600) | 0}h ago`
        : s < 86400 * 60
          ? `${(s / 86400) | 0}d ago`
          : new Date(t * 1000).toLocaleDateString();
};

/** A link that opens outside the app, in a new tab. */
export function extLink(cls: string, text: string, href: string) {
  const a = make('a', cls, text) as HTMLAnchorElement;
  if (/^https?:\/\//i.test(href)) Object.assign(a, { href, target: '_blank', rel: 'noopener' }); // never javascript: from a server field
  return a;
}

/** "dir/sub/" muted + "file.ts" emphasized. */
export function pathEl(cls: string, p: string) {
  const e = make('span', cls),
    i = p.lastIndexOf('/') + 1;
  e.append(p.slice(0, i), make('b', '', p.slice(i)));
  e.title = p;
  return e;
}

/** Scroll `scroller` so what in it is marked `data-reveal` (a line to show) sits a third of the way down. `scroller`
 *  must be positioned. Offsets rather than screen rects, so it's right at any canvas zoom. */
export function revealIn(scroller: HTMLElement) {
  let top = 0,
    e = scroller.querySelector<HTMLElement>('[data-reveal]');
  if (!e) return;
  for (; e && e !== scroller; e = e.offsetParent as HTMLElement | null) top += e.offsetTop; // reads only: one layout
  scroller.scrollTop = top - scroller.clientHeight / 3;
}

/** A brief outline flash drawing the eye to an element. Web Animations: no forced layout, safe to call often. */
let quietUntil = 0;
/** Flash an outline around an element to draw the eye to it (skipped while pings are quieted, e.g. during a replay). */
export const ping = (el: HTMLElement) => {
  if (performance.now() < quietUntil || !el.isConnected) return;
  const c = getComputedStyle(document.documentElement).getPropertyValue('--accent').trim();
  const to = reducedMotion() ? '3px' : '9px'; // reduced motion: the outline fades where it is instead of spreading
  el.animate(
    [
      { outline: `2px solid ${c}`, outlineOffset: '3px' },
      { outline: '2px solid transparent', outlineOffset: to },
    ],
    { duration: 650, easing: 'cubic-bezier(.22,1,.36,1)' },
  );
};
const still = matchMedia('(prefers-reduced-motion: reduce)');
/** Has the user asked for less motion? (For script-driven motion like smooth scrolling; CSS has its own fallback.) */
export const reducedMotion = () => still.matches;
/** A phone's screen: the width the stylesheets' phone rules go by. */
export const phone = matchMedia('(max-width:480px)');
const SPIN_TURN_MS = 800; // one turn of a refresh icon: the least it spins, so a quick reload still shows it happened
const spins = new WeakMap<HTMLElement, { running: number; turn?: Animation }>();
/** A refresh button's icon spins while `work` runs (and while any other work it started is still going), ending on a
 *  whole turn; with reduced motion it's dimmed instead (CSS, on aria-busy). Returns what `work` gives. */
export async function spinWhile<T>(button: HTMLElement, work: Promise<T>): Promise<T> {
  let spin = spins.get(button);
  if (!spin) spins.set(button, (spin = { running: 0 }));
  spin.running++;
  button.setAttribute('aria-busy', 'true');
  const icon = button.querySelector('svg');
  if (!spin.turn && icon && !reducedMotion())
    spin.turn = icon.animate([{ transform: 'rotate(0)' }, { transform: 'rotate(360deg)' }], {
      duration: SPIN_TURN_MS,
      iterations: Infinity,
    });
  try {
    const [result] = await Promise.all([work, new Promise(done => setTimeout(done, SPIN_TURN_MS))]);
    return result;
  } finally {
    if (--spin.running === 0) {
      button.removeAttribute('aria-busy');
      const turn = spin.turn;
      spin.turn = undefined;
      // let the turn under way finish rather than snap back
      turn?.effect?.updateTiming({ iterations: Math.ceil(Number(turn.currentTime ?? 0) / SPIN_TURN_MS) || 1 });
    }
  }
}
/** No pings while something rebuilds in bulk (replaying a saved session would flash every file it touched). */
export const quietPings = (on: boolean) => {
  quietUntil = on ? Infinity : 0;
};

/** In-app confirmation (instead of the browser's native confirm()). Resolves true when the action button is chosen. */
export function confirmBox(title: string, body: string, action: string, cancel = 'Cancel'): Promise<boolean> {
  const d = $<HTMLDialogElement>('#confirm');
  d.querySelector('h2')!.textContent = title;
  d.querySelector('p')!.textContent = body;
  d.querySelector<HTMLButtonElement>('button[value=ok]')!.textContent = action;
  d.querySelector<HTMLButtonElement>('button[value=""]')!.textContent = cancel;
  d.returnValue = '';
  d.onclick = e => {
    if (e.target === d) d.close('');
  }; // click outside the box = cancel
  d.showModal();
  return new Promise(res => d.addEventListener('close', () => res(d.returnValue === 'ok'), { once: true }));
}

/** A short message at the bottom of the screen that goes away by itself: for failures nobody would otherwise see. */
export function toast(text: string) {
  const t = stacked(make('p', 'toast', text));
  setTimeout(() => t.remove(), 6000);
}

/** A message that stays until the caller removes it (or hides it and shows it again): for states that last, like
 *  "not saving". `actions` are its buttons. Toasts and notices stack instead of covering each other. */
export function notice(text: string, ...actions: HTMLElement[]) {
  const n = stacked(make('p', 'toast notice'));
  n.append(make('span', '', text), ...actions);
  return n;
}
let stack: HTMLElement | undefined;
/** Add a message to the stack of toasts and notices in the corner. */
function stacked(el: HTMLElement) {
  stack ??= document.body.appendChild(make('div', 'float notices'));
  el.setAttribute('role', 'status');
  stack.append(el);
  return el;
}

/** `f`, run at most once per frame, with the latest arguments: for pointermove, scroll and wheel handlers. */
export function perFrame<A extends unknown[]>(f: (...a: A) => void) {
  let raf = 0,
    last: A;
  return (...a: A) => {
    last = a;
    if (!raf)
      raf = requestAnimationFrame(() => {
        raf = 0;
        f(...last);
      });
  };
}
