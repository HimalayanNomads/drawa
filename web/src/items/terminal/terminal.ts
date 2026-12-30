// Terminal windows: a real shell per window (vim, htop, tmux, a dev server), on a pseudo-terminal the server opens
// (internal/term). Keys go out in one POST per frame; output comes back on the page's one /api/events stream as
// `_t` lines, from the offset the window has drawn up to, so a reload replays what the server kept. Ctrl+` or Ctrl+K's
// "New terminal" opens one; the modes (terminal and normal, as in Neovim) are in xterm.ts.

import { items, onGone, savedRect } from '../../canvas/core/items';
import { centerOn, spotBeside } from '../../canvas/core/placement';
import { referable } from '../../canvas/core/refs';
import { removable } from '../../canvas/core/select';
import { changed } from '../../canvas/core/view';
import { makeWindow, removeButton, setTitle, winTitle } from '../../canvas/core/window';
import { api, post } from '../../lib/api';
import { onDisconnect } from '../../lib/connection';
import { button, ICON, iconButton, make, perFrame, toast, uuid } from '../../lib/dom';
import { command } from '../../lib/keys';
import { onPrefs } from '../../lib/prefs';
import { each, persist } from '../../lib/store';
import { onTheme } from '../../lib/theme';
import { restream, streamWith } from '../../session/card/live';
import { newSession, nothingToWorkIn } from '../../session/card/session';
import { type SavedTerminal, type TerminalOutput, TerminalState } from '../../types/terminal';
import { type Emulator, emulator, looks, palette } from './xterm';
import './termprefs';

interface Shell {
  item: HTMLElement;
  id: string; // the server's id for the shell ('' until it opened)
  drawn: number; // the output offset drawn so far
  emulator?: Emulator;
  pending: Uint8Array; // keys typed and not sent yet
  sending: boolean; // a keys request is on its way: the next waits for it, so keys arrive in order
  size: string; // the cols x rows last sent
  banner: HTMLElement;
  fitNow?: () => void; // fit the emulator to the window now (before a shell starts at its size)
  watch?: ResizeObserver; // refits it when the window's size changes
  named: boolean; // the user renamed the tab: the shell's title no longer replaces it
  shellTitle: string; // the tab title the shell last set
  // titles the tab showed while following: renaming back to one (Undo, however many steps) follows the shell again.
  // ponytail: grows by one per distinct title, and renaming to an old folder name by hand also follows
  seen: Set<string>;
}
const shells = new Map<HTMLElement, Shell>();
let supported: boolean | undefined;
const SCROLLBACK_SENT = 200; // lines of scrollback an agent receives with the screen
const KEYS_CHUNK = 32 << 10; // bytes per keys request: the server takes at most 64 KB
const KEYS_HELD = 1 << 20; // keys kept while no shell takes them (one is starting, or never did): the rest is dropped

/** Send what's been typed: one request at a time (so keys can't overtake each other or pile up while a program isn't
 *  reading), a big paste in chunks. Keys the program wouldn't take (503) are dropped, and the toast says so. */
async function sendKeys(shell: Shell) {
  if (shell.sending) return;
  shell.sending = true;
  try {
    while (shell.pending.length && shell.id) {
      const chunk = shell.pending.subarray(0, KEYS_CHUNK);
      shell.pending = shell.pending.slice(KEYS_CHUNK);
      try {
        await post('term', { op: 'keys', id: shell.id, bytes: btoa(String.fromCharCode(...chunk)) });
      } catch (e) {
        const lost = chunk.length + shell.pending.length;
        shell.pending = new Uint8Array();
        if ((e as { status?: number }).status === 503)
          toast(
            `The program in this terminal isn't reading input: up to ${lost.toLocaleString()} bytes of typing were dropped.`,
          );
      }
    }
  } finally {
    shell.sending = false;
  }
}

referable('terminal', {
  icon: '❯',
  name: 'terminal',
  status: item => (item.dataset.state === TerminalState.Running ? undefined : 'ended'),
  copy: item => screenText(item),
  content: (item, label) => ({
    text: `Terminal "${label}" from my canvas (its screen and recent output):\n\n${screenText(item)}`,
  }),
});

/** The item's screen and the scrollback above it, as plain text. */
function screenText(item: HTMLElement) {
  const term = shells.get(item)?.emulator?.term;
  if (!term) return '';
  const buffer = term.buffer.active,
    lines: string[] = [];
  for (let index = Math.max(0, buffer.length - term.rows - SCROLLBACK_SENT); index < buffer.length; index++)
    lines.push(buffer.getLine(index)?.translateToString(true) ?? '');
  return lines.join('\n').trimEnd();
}

// every running terminal's output rides the page's one stream
streamWith({
  key: () =>
    live()
      .map(shell => shell.id)
      .sort()
      .join(),
  query: () => {
    const list = live().map(shell => `${shell.id}:${shell.drawn}`);
    return list.length ? `t=${list.join()}` : '';
  },
  take: message => {
    if (typeof message._t !== 'string') return;
    const shell = [...shells.values()].find(candidate => candidate.id === message._t);
    if (!shell) return;
    if (message.data !== undefined) return output(shell, message as TerminalOutput);
    if (message.exit !== undefined) ended(shell, TerminalState.Exited, `Shell exited (code ${message.exit})`);
    else if (message.gone) ended(shell, TerminalState.Gone, 'Shell ended (the server restarted)');
  },
  dropped: () => leaveFullscreen(), // the server died: at once, not after the reachability check's two misses
});
/** The windows whose shell is running and on the canvas (one parked by a delete still has Undo: not read meanwhile),
 *  once their emulator has loaded: output read before then would count as drawn without ever being shown. */
const live = () =>
  [...shells.values()].filter(
    shell => shell.id && shell.emulator && shell.item.isConnected && shell.item.dataset.state === TerminalState.Running,
  );

/** A shell's title as a tab: without the user@host part, and a deep leading folder as its last two names (the tab
 *  cuts off the end, where the folder you're in is). What follows the folder ("~/proj: vim a.ts") is kept. */
function tabTitle(title: string) {
  const text = title.replace(/^[^@\s]+@[^:\s]+:\s*/, '').trim(),
    [, path = '', rest = ''] = /^([~/].*?)(:\s.*)?$/s.exec(text) ?? [], // a folder may hold spaces; ": " ends it
    names = path.split('/');
  return names.length > 3 ? `…/${names.slice(-2).join('/')}${rest}` : text;
}

function output(shell: Shell, message: TerminalOutput) {
  if (message.to <= shell.drawn) return; // a re-opened stream sending what's drawn already
  const bytes = Uint8Array.from(atob(message.data), char => char.charCodeAt(0));
  shell.emulator?.term.write(bytes.subarray(Math.max(0, shell.drawn - message.from)));
  shell.drawn = message.to;
}

function ended(shell: Shell, state: TerminalState, why: string) {
  if (shell.item.contains(document.fullscreenElement)) leaveFullscreen(); // its Restart is on the page, not stuck behind a locked keyboard
  shell.item.dataset.state = state;
  shell.banner.firstChild!.textContent = why;
  shell.banner.hidden = false;
  restream();
}

/** Start a shell for the window (a new one, or after Restart), sized to it. */
async function start(shell: Shell) {
  const term = shell.emulator!.term;
  shell.fitNow?.();
  if (shell.id) post('term', { op: 'close', id: shell.id }).catch(() => {}); // Restart: free the ended shell's place
  try {
    const { id } = await post('term', { op: 'open', cols: term.cols, rows: term.rows });
    Object.assign(shell, { id, drawn: 0, size: `${term.cols}x${term.rows}` });
    shell.item.dataset.state = TerminalState.Running;
    shell.banner.hidden = true;
    changed();
    restream();
    void sendKeys(shell); // what was typed while it opened
  } catch (error) {
    ended(shell, TerminalState.Gone, `Couldn't start a shell: ${(error as Error).message}`);
  }
}

/** A terminal window. A new one (no `shell`) starts a shell and takes the keyboard; a restored one reattaches. */
export function terminalWindow(saved: Partial<SavedTerminal> = {}) {
  const { el: item, body } = makeWindow({
    kind: 'terminal',
    cls: 'tnode',
    title: saved.title ?? 'Terminal',
    minW: 240,
    minH: 140,
    rect: saved.rect ?? spotBeside(null, 640, 400),
    actions: [
      iconButton(
        ICON.expand,
        'Fullscreen: Ctrl+W, Ctrl+T and Ctrl+N go to the shell (Chrome, Edge); hold Esc to leave',
        () => void fullscreen(shell),
      ),
      removeButton('Close terminal (its shell is stopped once Undo is gone)', closeShell),
    ],
  });
  item.dataset.id = saved.id ?? uuid();
  item.dataset.state = TerminalState.Running;
  const frame = body.appendChild(make('div', 'tframe')),
    screen = frame.appendChild(make('div', 'tscreen'));
  const banner = body.appendChild(make('div', 'tbanner'));
  banner.append(
    make('span'),
    button('Restart', 'btn', () => void start(shell)),
  );
  banner.hidden = true;
  const shell: Shell = {
    item,
    id: saved.shell ?? '',
    drawn: 0,
    pending: new Uint8Array(),
    sending: false,
    size: '',
    banner,
    named: saved.named ?? (saved.title != null && saved.title !== 'Terminal'), // layouts from before `named`
    shellTitle: '',
    seen: new Set(),
  };
  if (!shell.named) shell.seen.add(saved.title ?? 'Terminal');
  item.addEventListener('rename', event => {
    const name = (event as CustomEvent<string>).detail;
    shell.named = !shell.seen.has(name) && name !== shell.shellTitle;
    // undoing a rename gives back the title from then: show where the shell is now
    if (shell.named || !shell.shellTitle || name === shell.shellTitle) return;
    setTitle(item, shell.shellTitle, false);
  });
  shells.set(item, shell);
  const flush = perFrame(() => void sendKeys(shell));
  void emulator(screen, frame, bytes => {
    if (shell.pending.length + bytes.length > KEYS_HELD) return; // nothing's taking them: don't grow without end
    const all = new Uint8Array(shell.pending.length + bytes.length);
    all.set(shell.pending);
    all.set(bytes, shell.pending.length);
    shell.pending = all;
    flush();
  }).then(made => {
    if (!shells.has(item)) return made.term.dispose(); // closed while it loaded
    shell.emulator = made;
    // the tab follows the shell's title (bash's default prompt sets "user@host: cwd", vim the file, ssh the host)
    // until you rename it. ponytail: no running command, branch or exit code; those need shell integration (OSC 133/7
    // hooks added to the shell's startup), add if the title isn't enough
    made.term.onTitleChange(title => {
      shell.shellTitle = tabTitle(title);
      if (!shell.shellTitle) return;
      shell.seen.add(shell.shellTitle);
      if (shell.named) return;
      setTitle(item, shell.shellTitle, false); // saved with the next real change
    });
    const fit = () => {
      if (!frame.clientWidth || !frame.clientHeight) return; // collapsed
      made.fit.fit();
      const size = `${made.term.cols}x${made.term.rows}`;
      if (size === shell.size || !shell.id) return;
      shell.size = size;
      post('term', { op: 'resize', id: shell.id, cols: made.term.cols, rows: made.term.rows }).catch(() => {});
    };
    shell.fitNow = fit;
    shell.watch = new ResizeObserver(perFrame(fit));
    shell.watch.observe(frame);
    if (shell.id) return restream(); // reattach: the stream replays what the server kept, then the resize makes full-screen programs redraw
    void start(shell);
    if (saved.rect) return; // restored before its shell ever started: no keyboard grab on reload
    centerOn(item);
    made.term.focus();
  });
  return item;
}

/** Browsers keep Ctrl+W, Ctrl+T and Ctrl+N from every page, except in fullscreen with the keyboard locked
 *  (Chromium's Keyboard Lock): there they reach the shell, and holding Esc leaves. */
async function fullscreen(shell: Shell) {
  const body = shell.item.querySelector<HTMLElement>('.win-b')!; // the body, so the Restart banner comes along
  try {
    await body.requestFullscreen();
    await (navigator as NavigatorWithKeyboard).keyboard?.lock();
  } catch {
    /* refused (no user gesture, or Firefox has no lock): plain fullscreen, or none */
  }
  shell.emulator?.term.focus();
}
interface NavigatorWithKeyboard {
  keyboard?: {
    lock: () => Promise<void>;
    unlock: () => void;
  };
}
/** Out of fullscreen, keyboard unlocked. Leaving terminal mode (Ctrl+\), a shell ending and the server going away all
 *  do it, so a locked keyboard always has a way out besides holding Esc. */
export function leaveFullscreen() {
  if (document.fullscreenElement?.closest('.tnode')) document.exitFullscreen().catch(() => {});
}
onDisconnect(leaveFullscreen);
document.addEventListener('fullscreenchange', () => {
  if (!document.fullscreenElement) (navigator as NavigatorWithKeyboard).keyboard?.unlock();
});
// Ctrl+W in terminal mode (deleting a word, to the shell) closes the tab in every browser: ask first instead. The shells
// themselves would survive (the server keeps them), but the page and what you were doing wouldn't.
addEventListener('beforeunload', event => {
  if (document.activeElement?.closest('.tnode [data-own-keys]')) event.preventDefault();
});

/** The item is gone for good (Undo expired): stop its shell. */
function closeShell(item: HTMLElement) {
  const shell = shells.get(item);
  shells.delete(item);
  if (shell?.id) post('term', { op: 'close', id: shell.id }).catch(() => {});
  shell?.watch?.disconnect();
  shell?.emulator?.term.dispose();
  restream();
  if (nothingToWorkIn()) newSession(); // the last terminal of a canvas without sessions: start one, as closing the last card does
}
onGone(item => {
  if (item.dataset.kind === 'terminal' && shells.has(item)) closeShell(item);
});

removable('terminal', null); // a deleted selection clicks its ×: Undo, then the shell stops

onPrefs(() => {
  for (const shell of shells.values()) {
    if (!shell.emulator) continue;
    Object.assign(shell.emulator.term.options, looks());
    shell.fitNow?.(); // a new font size: more or fewer rows and columns
  }
});

// a shell shown in two tabs (its own, and the canvas's) has one size: that of the tab you're at
addEventListener('focus', () => {
  for (const shell of shells.values()) {
    shell.size = '';
    shell.fitNow?.();
  }
});

onTheme(() => {
  for (const shell of shells.values()) if (shell.emulator) shell.emulator.term.options.theme = palette();
});

/** Open a new terminal, if the server can run one here. */
export async function newTerminal() {
  supported ??= await api<{ supported: boolean }>('term')
    .then(answer => answer.supported)
    .catch(() => undefined);
  if (supported === false) return toast("Terminals aren't supported on this system.");
  terminalWindow();
}

command({
  label: 'New terminal',
  group: 'Items',
  keys: ['Control+Backquote'], // Ctrl on a Mac too: macOS keeps Cmd+` for switching windows
  run: () => void newTerminal(),
  anywhere: true, // a Ctrl combo types nothing: works from a message box too, as Ctrl+K does
});

// described on the ? sheet (xterm.ts handles them)
command({
  label: 'Terminal: to normal mode (canvas keys work again)',
  group: 'Windows',
  alone: true,
  keys: ['Control+Backslash'],
});
command({ label: 'Terminal: back to terminal mode', group: 'Windows', alone: true, keys: ['i'] });
command({ label: 'Terminal: copy the selection', group: 'Windows', alone: true, keys: ['Control+Shift+c'] });
command({ label: 'Terminal: paste', group: 'Windows', alone: true, keys: ['Control+Shift+v'] });

persist(
  'terminals',
  () =>
    items('terminal').map(
      (item): SavedTerminal => ({
        id: item.dataset.id!,
        shell: shells.get(item)?.id ?? '',
        title: winTitle(item),
        named: !!shells.get(item)?.named, // always written: a missing one means a layout from before it
        rect: savedRect(item),
      }),
    ),
  (list: SavedTerminal[]) => each(list, saved => void terminalWindow(saved)),
);
