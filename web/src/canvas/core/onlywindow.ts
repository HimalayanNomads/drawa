// A tab showing one window of the canvas (lib/only.ts), and the canvas tab's side of it. That tab loads only what its
// window needs from the saved layout and never saves it: the canvas tab does all the saving. So an edit made there to
// something kept in the layout (a scratchpad, a diagram) is sent to the canvas tab, which makes the same edit and
// answers; no answer means no canvas tab is open, and the tab says the edit isn't saved.
import { button, make, notice, project } from '../../lib/dom';
import { only, onlyCard } from '../../lib/only';
import { saving } from '../../lib/tabs';
import { isFull, toggleFull } from './fullview';
import { byIds, unhide } from './items';
import { copyOf } from './refs';
import { updaterOf } from './tools';
import { onChange } from './view';
import { titleOf } from './window';

/** Between the tabs. From a window's own tab: `text`, its window's text now (none: asking for the canvas's), or
 *  `looking`, whether you're at that tab. From the canvas tab: `held`, the text it holds for that window, or `awake`,
 *  it has just loaded. */
type Message =
  | { id: string; text?: string }
  | { id: string; looking: boolean }
  | { id: string; held: string }
  | { awake: true };
const channel = new BroadcastChannel('drawa:own-tab');
const tell = (message: Message) => channel.postMessage(message);

/** A window whose text lives in the saved layout and can be set from outside: how to read it and how to set it. */
function editable(el: HTMLElement | undefined) {
  const read = el && copyOf(el.dataset.kind!),
    update = el && updaterOf(el.dataset.kind!);
  return read && update ? { read: () => read(el), write: (text: string) => update(el, { text }) } : undefined;
}

/* ---------- the canvas tab ---------- */
const looking = new Set<string>(); // windows you're looking at in their own tabs
/** Are you at this window's own tab right now? (Its card doesn't need an alert, then.) */
export const seenInOwnTab = (id: string) => looking.has(id);

/** Take edits from windows' own tabs, and pass on the ones made here. */
export function serveOwnTabs() {
  const held = new Map<string, string>(); // windows open in their own tab -> the text both sides have
  channel.onmessage = async ({ data }: MessageEvent<Message>) => {
    if (!('id' in data)) return;
    if ('looking' in data) return void looking[data.looking ? 'add' : 'delete'](data.id);
    if ('held' in data || !saving()) return; // another canvas tab, which isn't the one saving, has nothing to say
    const window = editable(byIds().get(data.id));
    if (!window) return;
    if (data.text !== undefined && data.text !== window.read()) {
      held.set(data.id, data.text); // before the write, whose own change must not be sent back
      await window.write(data.text);
    }
    const text = window.read();
    held.set(data.id, text);
    tell({ id: data.id, held: text });
  };
  onChange(viewOnly => {
    if (viewOnly || !held.size) return;
    const found = byIds();
    for (const [id, last] of held) {
      const text = editable(found.get(id))?.read();
      if (text === undefined || text === last) continue;
      held.set(id, text);
      tell({ id, held: text });
    }
  });
  tell({ awake: true });
}

/* ---------- the window's own tab ---------- */
/** How a saved window is told apart: by id, a file's by its path, a card by its own. */
type Entry = { id?: string; path?: string; cid?: string };
/** The saved slices with one entry per window. */
const LISTS = ['docs', 'diagrams', 'snippets', 'images', 'terminals'];
/** The parts of the saved layout this tab loads: its window, and the card that window comes from. */
export function onlyPart(all: Record<string, unknown>) {
  const part: Record<string, unknown> = {};
  // (`model` and `mode` are how older layouts saved a card's choices)
  for (const key of ['nodes', 'plans', 'agents', 'dismissed', 'drafts', 'ink', 'view', 'model', 'mode'])
    part[key] = all[key];
  /** The entries of a saved list this tab wants. */
  const pick = (list: unknown, wanted: (entry: Entry) => boolean) =>
    Array.isArray(list) ? list.filter(entry => entry && wanted(entry)) : undefined;
  for (const key of LISTS) part[key] = pick(all[key], entry => entry.id === only);
  part.previews = pick(all.previews, entry => `preview:${entry.path}` === only);
  part.cards = pick(all.cards, entry => entry.cid === onlyCard);
  if (only === 'git' || only === 'github') part[only] = all[only];
  return part;
}

const WAIT = 8000; // a card with no transcript yet is rebuilt from its live output: its windows turn up a little later
/** Show the window in this tab, once it's there; say so if it isn't, or when it goes. */
export function showOnly() {
  let el: HTMLElement | undefined,
    shown = new AbortController(); // ends what's listening for the window shown now
  const missing = () => {
    document.body.append(gone());
  };
  const late = setTimeout(missing, WAIT);
  const show = () => {
    if (el) {
      if (!el.isConnected) {
        el = undefined;
        shown.abort();
        missing();
      }
      return;
    }
    el = byIds().get(only);
    if (!el) return;
    clearTimeout(late);
    document.querySelector('.only-gone')?.remove();
    unhide(el);
    if (!isFull(el)) toggleFull(el);
    shown = new AbortController(); // (it can come back: a card rebuilt, an undo)
    followTitle(el);
    keepInput(el, shown.signal);
    syncEdits(el, shown.signal);
  };
  onChange(show);
  show();
  const look = () => tell({ id: onlyCard || only, looking: document.hasFocus() && !document.hidden });
  for (const event of ['focus', 'blur']) addEventListener(event, look);
  addEventListener('pagehide', () => tell({ id: onlyCard || only, looking: false }));
  // a canvas tab that has just loaded doesn't know yet
  channel.addEventListener('message', ({ data }: MessageEvent<Message>) => 'awake' in data && look());
  look();
}

/** What the tab shows when its window isn't on the canvas (closed there, or an old link). */
function gone() {
  const box = make('div', 'only-gone'),
    link = make('a', 'btn', 'Open the canvas');
  link.href = '/';
  box.append(make('p', '', 'This window isn’t on the canvas any more.'), link);
  return box;
}

/** The browser tab is named after the window, whatever renames it. */
function followTitle(el: HTMLElement) {
  const name = () => (document.title = `${titleOf(el)} · ${project.name}`);
  const tab = el.querySelector(':scope > .win-h .t');
  if (tab) new MutationObserver(name).observe(tab, { childList: true, characterData: true, subtree: true });
  name();
}

/** Text typed here and not sent (a message, a commit message, a comment) isn't in the saved layout: closing the tab asks
 *  first. A terminal and the code editors look after their own. */
function keepInput(el: HTMLElement, signal: AbortSignal) {
  if (updaterOf(el.dataset.kind!)) return; // saved through the canvas tab
  const typed = new Set<HTMLTextAreaElement>();
  el.addEventListener(
    'input',
    event => {
      if (event.target instanceof HTMLTextAreaElement && !event.target.closest('.xterm')) typed.add(event.target);
    },
    true,
  );
  addEventListener(
    'beforeunload',
    event => {
      if ([...typed].some(field => field.isConnected && field.value.trim())) event.preventDefault();
    },
    { signal },
  );
}

/** Keep the window's text the same here and on the canvas, which saves it. */
function syncEdits(el: HTMLElement, signal: AbortSignal) {
  const window = editable(el);
  if (!window) return;
  let agreed = window.read(), // the text the canvas tab last said it holds
    timer = 0,
    unanswered = 0;
  const unsaved = notice(
    'This edit isn’t saved: the canvas isn’t open. Keep this tab until it is.',
    button('Open the canvas', '', () => void globalThis.open('/', '_blank')),
  );
  unsaved.hidden = true;
  signal.addEventListener('abort', () => {
    clearTimeout(timer);
    clearTimeout(unanswered);
    unsaved.remove();
  });
  /** Send this tab's text if it changed, else ask for the canvas's. */
  const send = () => {
    const text = window.read(),
      dirty = text !== agreed;
    tell(dirty ? { id: only, text } : { id: only });
    clearTimeout(unanswered);
    if (dirty) unanswered = globalThis.setTimeout(() => (unsaved.hidden = false), 1500);
  };
  onChange(() => {
    if (window.read() === agreed) return;
    clearTimeout(timer);
    timer = globalThis.setTimeout(send, 200); // as you type: the last of a burst
  }, signal);
  const hear = ({ data }: MessageEvent<Message>) => {
    if ('awake' in data) return send();
    if (!('held' in data) || data.id !== only) return;
    const mine = window.read(),
      dirty = mine !== agreed;
    clearTimeout(unanswered);
    unsaved.hidden = true;
    agreed = data.held;
    if (data.held === mine) return;
    // changed on the canvas: shown here, unless you've typed since (yours is on its way there, and the last edit wins)
    if (dirty) return send();
    void window.write(data.held);
  };
  channel.addEventListener('message', hear, { signal });
  addEventListener('beforeunload', event => window.read() !== agreed && event.preventDefault(), { signal });
  send();
}
