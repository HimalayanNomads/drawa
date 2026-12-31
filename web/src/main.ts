// biome-ignore-all assist/source/organizeImports: import order here is evaluation order, which sets registration order (see CLAUDE.md)
// Boot: wire the toolbar and panels, restore the canvas, load history + files.
// Features register themselves on import (saved-layout slices, referable kinds); the imports below are the app.
import './lib/fonts'; // applies the saved font choice right away
import { isDark, toggleTheme } from './lib/theme';
import { type Prefs, setPrefs } from './lib/prefs';
import './lib/uimode'; // full or minimal interface, from your settings file (lib/prefs.ts)
import { setSettingsOpen } from './lib/settings'; // the Settings panel, opened from the ☰ menu
import { startTour, tourDue } from './lib/tour'; // the guided tour: by itself on a first launch, again from Settings › Help
import { symbolsOn } from './lib/symbols'; // code symbols for Ctrl+K and diffs; its Settings control asks the server whether ctags is there
import './lib/voicesettings'; // Settings › Voice: the engines for voice typing and spoken replies, and the local voices
import './lib/tooltip'; // the app's own tooltips for every title="…"
import './lib/update'; // checks GitHub for a newer release and offers to install it
import { api } from './lib/api';
import { $, LUCIDE, phone, project, typing, pressed } from './lib/dom';
import { command } from './lib/keys';
import { showHelp, showTip } from './lib/help';
import { persist, restore, saveSoon } from './lib/store';
import { only } from './lib/only';
import { onReconnect } from './lib/connection';
import { apply, zoomAt, onChange, stage, TINTS, view as camera } from './canvas/core/view';
import { fit } from './canvas/core/placement';
import { edgeGrip } from './canvas/core/drag';
import { rect, items } from './canvas/core/items';
import { redraw } from './canvas/graph/graph';
import { anyFull } from './canvas/core/fullview';
import './canvas/core/nav'; // pan, wheel, minimap, zoom buttons
import './canvas/ink/shapes'; // moving and resizing drawn shapes in Select mode
import { setDrawing, drawing } from './canvas/ink/ink';
import { setMode } from './canvas/core/mode';
import { selected } from './canvas/core/select'; // also Ctrl/Cmd+A, Delete, arrow-key nudges
import { addImage } from './items/image/image';
import { noteHere } from './items/notes';
import { docWindow } from './items/doc';
import './items/diagram';
import './items/plan/plan';
import './items/snippet/snippet';
import './items/image/image';
import { showAgent } from './items/agent';
import './items/group/group'; // Ctrl+G groups the selected windows into a frame
import './items/preview/preview'; // Ctrl+K opens project files in windows
import { newTerminal } from './items/terminal/terminal'; // Ctrl+` opens a shell in a window
import { openFinder } from './canvas/core/find';
import { onlyPart, serveOwnTabs, showOnly } from './canvas/core/onlywindow'; // a window in a browser tab of its own
import { menuSection, openMenu } from './canvas/core/menu'; // the right-click menu: a window's tab, the empty canvas; the ☰ menu
import './canvas/core/winkeys'; // W steps through windows, M collapses, Shift+F full view...
import './canvas/core/layers'; // bring forward / send back: the tab's right-click menu, the selection bar, ] / [
import './canvas/core/tidy'; // Tidy lane: re-flow a card's windows into a column on demand
import './canvas/core/windowsload'; // a card's windows as saved: which are inside it, the tab it shows
import './canvas/core/cardtabs'; // the tabs inside a card: the windows pulled into it
import { toggleGit } from './items/git/git';
import { openGitHub } from './items/github/github';
import { loadTree, closeInspector, showTab } from './panels/files';
import { reloadFiles, wordFileFind } from './panels/filefind';
import { closeSessions, sessionsOpen, SESSIONS_KEYS, toggleSessions } from './panels/windowspane';
import { cards, cur, newSession, meta, cycleCards, nextWaiting, nothingToWorkIn } from './session/card/session';
import { attach } from './session/card/live';
import { refreshModels, seedInfo } from './session/card/gen';
import { loadSessions } from './session/card/history';
import { startHostRuns } from './session/card/remote';
import './session/card/notifysettings'; // Settings › Notifications: the browser switch and its status
import { startHandoff } from './session/share/handoff';
import { startShare } from './session/share/panel';
import './session/share/sharedwin'; // shared windows: their kind, menu entries and saved layout
import { DrawerPane } from './types/drawer';
import { drawerPane, drawerOpen, toggleDrawer, closeDrawer } from './panels/drawer';
import { agentsReady, installed, lastAgent, setLastAgent, title, blurb, chooser } from './lib/agents';

const inspector = $('#inspector');
const HISTORY_KEYS = '$mod+Shift+h',
  FILES_KEYS = '$mod+Shift+e',
  SETTINGS_KEYS = '$mod+Comma'; // the physical key, as editors bind it
drawerPane(DrawerPane.History, {
  title: 'History',
  search: '#sessfind',
  load: loadSessions,
});
drawerPane(DrawerPane.Files, {
  title: 'Files',
  search: '#filefind',
  load: reloadFiles,
  opening: wordFileFind,
});

$('#btn-new').onclick = () => newSession();

// The ☰ menu, top left: what's used now and then (the tools you reach for often are the islands' buttons). Its rows
// are a menu section only this button asks for, so it gets the right-click menu's keys and look.
const menuButton = $('#btn-menu');
// the canvas's background pattern and color live in Settings (canvas/core/view.ts owns those controls); Ctrl+K
// switches them too. Set once, so they stay out of the menu.
const BACKGROUNDS: Record<Prefs['canvasBg'], string> = { dots: 'Dots', grid: 'Grid', plain: 'Plain' };
const backgrounds = Object.keys(BACKGROUNDS) as Prefs['canvasBg'][];
for (const canvasBg of backgrounds)
  command({ label: `Canvas background: ${BACKGROUNDS[canvasBg]}`, group: 'Canvas', run: () => setPrefs({ canvasBg }) });
const tints = Object.keys(TINTS) as Prefs['canvasTint'][];
for (const canvasTint of tints)
  command({ label: `Canvas color: ${TINTS[canvasTint]}`, group: 'Canvas', run: () => setPrefs({ canvasTint }) });
menuSection(
  '',
  () => [
    { label: 'History', icon: LUCIDE.history, keys: HISTORY_KEYS, run: () => toggleDrawer(DrawerPane.History) },
    { label: 'Files', icon: LUCIDE.files, keys: FILES_KEYS, run: () => toggleDrawer(DrawerPane.Files) },
    { label: isDark() ? 'Light mode' : 'Dark mode', icon: isDark() ? LUCIDE.sun : LUCIDE.moon, run: toggleTheme },
    { label: 'Settings', icon: LUCIDE.settings, keys: SETTINGS_KEYS, run: () => setSettingsOpen(true) },
    { label: 'Keyboard shortcuts', icon: LUCIDE.help, keys: '?', run: showHelp },
  ],
  true,
);
menuButton.onclick = () => {
  const box = menuButton.getBoundingClientRect();
  openMenu([], box.left, box.bottom + 6, [''], menuButton);
};

/** New session ▾: which agent a new card runs. The button itself (and N) starts the last one picked; with only one
 *  agent installed there's nothing to pick, so no chevron. */
function newSessionMenu() {
  const list = installed(),
    btn = $('#btn-new');
  if (list.length < 2) return;
  /** Name the agent a new session starts with on the New button. */
  const label = () => {
    btn.title = `New ${title(lastAgent())} session (N)`;
    btn.setAttribute('aria-label', btn.title);
  };
  const menu = chooser(
    'Agent for a new session',
    list.map(a => ({ value: a.name, text: a.title, desc: blurb(a.name) })),
    lastAgent(),
    v => {
      setLastAgent(v);
      label();
      newSession({ backend: v });
    },
    true,
  );
  menu.classList.add('newagent');
  btn.after(menu);
  label();
}
$('#btn-scratch').onclick = () => docWindow({ edit: true });
$('#btn-term').onclick = () => void newTerminal();
$('#btn-git').onclick = () => toggleGit();
$('#iclose').onclick = closeInspector;
for (const tab of document.querySelectorAll('.seg [data-r]')) pressed(tab, tab.classList.contains('on'));
for (const b of document.querySelectorAll<HTMLElement>('[data-r]'))
  b.onclick = () => showTab(b.dataset.r as 'changes' | 'viewer');

// a phone shares the layout but not the view: the computer's would open it on an empty part of the canvas, and saving
// its own would move the computer's. It opens on the session you were in (session/card/saved.ts). It's
// one or the other from load on: a window made narrow later still holds the computer's view, and a turned phone its own.
const onPhone = phone.matches;
let computerView: typeof camera | undefined;
persist(
  'view',
  () => (onPhone ? computerView : { ...camera }),
  v => {
    if (onPhone) computerView = v;
    else Object.assign(camera, v);
  },
  0,
);

// Inspector: drag its left edge to widen it.
edgeGrip(inspector, 360);

const PAN: Record<string, [number, number]> = {
  ArrowLeft: [-1, 0],
  ArrowRight: [1, 0],
  ArrowUp: [0, -1],
  ArrowDown: [0, 1],
};
const ZOOM: Record<string, number> = { '+': 1.25, '=': 1.25, '-': 1 / 1.25 };
let lastDown: EventTarget | null = null;
/** Fit the view to the selection, or to everything when nothing is selected. */
// with nothing selected, Shift+2 zooms to the window you last clicked in (a click in a window doesn't select it)
let clicked: HTMLElement | null = null;
addEventListener(
  'pointerdown',
  e => (clicked = (e.target as Element).closest?.<HTMLElement>('#world .item') ?? null),
  true,
);
const fitSelection = () => {
  const s = selected(),
    target = s.length ? s : clicked?.isConnected ? [clicked] : [];
  fit(true, target.length ? target.map(rect) : undefined);
};
/** Outside Draw mode, whose keys these are (P/A/E/T and 7/5/0/8 pick its tools, canvas/ink/ink.ts). */
const notDrawing = () => !drawing;
const noDialog = () => !document.querySelector('dialog[open]');
for (const c of [
  {
    label: 'Pan (Shift: farther)',
    keys: Object.keys(PAN).map(k => `[Shift]+${k}`),
    // unless the last click was in a window (its arrows scroll it) or a window is in full view; select.ts nudging a
    // selection comes first
    when: (e: KeyboardEvent) =>
      !anyFull() && ![e.target, lastDown].some(t => t instanceof Element && t.closest('.item, dialog')),
    key: (e: KeyboardEvent) => {
      const pan = PAN[e.key],
        step = e.shiftKey ? 400 : 80;
      camera.x -= pan[0] * step;
      camera.y -= pan[1] * step;
      apply(!e.repeat); // a held key moves at once: a glide per repeat would lag behind
    },
    tip: 'Arrow keys pan the canvas; hold `Shift` to go farther',
  },
  {
    label: 'Zoom in / out',
    keys: ['[Shift]++', '=', '-'],
    // not on the number row: Shift+0 types "=" on some layouts, "-" is Digit6 on AZERTY
    when: (e: KeyboardEvent) => !anyFull() && !e.code.startsWith('Digit'),
    key: (e: KeyboardEvent) => zoomAt(camera.k * ZOOM[e.key], undefined, undefined, true),
  },
  // Excalidraw's keys where we have the tool; the number row by its physical key (Shift+1 types "!")
  {
    label: 'Fit everything',
    keys: ['f', 'Shift+Digit1'],
    run: () => fit(),
    key: (e: KeyboardEvent) => (e.shiftKey || !drawing ? void fit() : false),
    tip: '`F` fits everything on screen; `Shift+2` zooms to the selection',
  },
  { label: 'Zoom to selection', keys: ['Shift+Digit2'], run: fitSelection },
  { label: 'Zoom to 100%', keys: ['Shift+Digit0'], run: () => zoomAt(1, undefined, undefined, true) },
  { label: 'Select mode', keys: ['v', 'Digit1'], when: notDrawing, run: () => setMode('select') },
  {
    label: 'Hand mode (or hold Space)',
    keys: ['h'],
    when: notDrawing,
    run: () => setMode('hand'),
    tip: 'Hold `Space` and drag to pan from any mode',
  },
])
  command({ ...c, group: 'Canvas' });
for (const c of [
  { label: 'New session', keys: ['n'], run: () => newSession() },
  {
    label: 'Next / previous session',
    keys: ['c', 'Shift+c'],
    key: (e: KeyboardEvent) => cycleCards(e.shiftKey ? -1 : 1),
    tip: '`C` steps through your sessions; `Enter` starts typing in one',
  },
  {
    label: 'Next session that needs you',
    keys: ['Alt+KeyJ'], // the physical key, as Alt+W
    anywhere: true,
    when: noDialog,
    run: nextWaiting,
    tip: '`Alt+J` jumps to the next session waiting for your answer',
  },
  {
    label: 'Type in the focused session',
    keys: ['Enter'],
    when: () => !!cur && document.activeElement === document.body,
    key: () => cur!.ta.focus(),
  },
  {
    label: 'Sticky note',
    keys: ['t'],
    when: notDrawing,
    run: noteHere,
    tip: '`T` drops a sticky note in the middle of the view',
  },
  {
    label: 'Scratchpad',
    keys: ['s'],
    when: notDrawing,
    run: () => docWindow({ edit: true }),
    tip: '`S` opens a scratchpad for Markdown, code and diagrams',
  },
  { label: 'Insert picture', keys: ['Digit9'], when: notDrawing, run: () => pickImage.click() },
  {
    label: 'Git',
    keys: ['g'],
    when: notDrawing,
    run: () => toggleGit(),
    tip: '`G` opens Git (pinned to the side) and closes it again: changes, commit and push',
  },
  { label: 'GitHub', keys: ['Shift+g'], run: () => openGitHub() },
  {
    label: 'Settings',
    keys: [SETTINGS_KEYS],
    anywhere: true,
    alone: true,
    when: noDialog,
    run: () => setSettingsOpen(true),
    tip: '`Ctrl+,` opens Settings',
  },
  {
    label: 'History',
    keys: [HISTORY_KEYS],
    anywhere: true, // a Ctrl/⌘ combo types nothing, so it works from a message box too, as Ctrl+K does
    when: noDialog,
    run: () => toggleDrawer(DrawerPane.History),
    tip: '`Ctrl+Shift+H` opens past sessions: search them by name, or paste a session ID to continue it',
  },
  {
    label: 'Files',
    keys: [FILES_KEYS],
    anywhere: true,
    when: noDialog,
    run: () => toggleDrawer(DrawerPane.Files),
    tip: '`Ctrl+Shift+E` opens the project files: search them by name, or code symbols',
  },
  {
    label: 'Sessions',
    keys: [SESSIONS_KEYS],
    anywhere: true, // from a message box too, where the focus usually is (a Mac's ∑ is given up for it)
    when: noDialog,
    run: toggleSessions,
    tip: '`Alt+W` lists your sessions: jump to one, or put it away with its windows',
  },
])
  command({ ...c, group: 'Items' });
/** A toolbar button's icon, for the right-click menu's New and Open sections. */
// the right-click menu's New and Open sections (canvas/core/menu.ts), with the toolbar's own icons
const iconOf = (sel: string) => $(sel).querySelector('svg')?.outerHTML;
menuSection('New', () => [
  { label: 'Session', icon: iconOf('#btn-new'), keys: 'N', run: () => newSession() },
  { label: 'Sticky note', icon: LUCIDE.note, keys: 'T', run: noteHere },
  { label: 'Scratchpad', icon: iconOf('#btn-scratch'), keys: 'S', run: () => docWindow({ edit: true }) },
  { label: 'Terminal', icon: iconOf('#btn-term'), keys: 'Ctrl+`', run: () => void newTerminal() },
]);
menuSection('Open', () => [
  { label: 'Git', icon: iconOf('#btn-git'), keys: 'G', run: () => toggleGit() },
  { label: 'GitHub', icon: LUCIDE.pr, keys: 'Shift+G', run: () => openGitHub() },
  {
    label: symbolsOn() ? 'Search files & symbols' : 'Search files & windows',
    icon: iconOf('#btn-find'),
    keys: 'Ctrl+K',
    run: openFinder,
  },
]);
command({
  label: 'Draw mode',
  group: 'Draw',
  keys: ['d'],
  run: () => setDrawing(!drawing),
  tip: '`D` draws on the canvas; `A` draws an arrow between two items',
});
addEventListener(
  'pointerdown',
  e => {
    lastDown = e.target;
  },
  true,
);
/** Is this a key from a hardware keyboard (not an on-screen keyboard or an IME)? */
// a key pressed outside a field means a hardware keyboard (an iPad's, say): show the launch tips even on touch.
// On-screen keyboards and IMEs send 'Unidentified'/'Process' or composing events, which aren't one
const keyboard = (e: KeyboardEvent) => {
  if (e.isComposing || e.key === 'Unidentified' || e.key === 'Process') return;
  if (!typing(e.target)) {
    document.documentElement.dataset.keys = '';
    removeEventListener('keydown', keyboard, true);
  }
};
addEventListener('keydown', keyboard, true);
// Esc backs out one layer: this registers after everything else's Esc, so anything nearer (Draw mode, full view, the
// selection, Settings) takes it first, and a field, menu or dialog with focus before any of them
/** The open list, side panel or drawer, nearest first, and how to close it. */
const closable = (): (() => void) | undefined =>
  sessionsOpen() ? closeSessions : !inspector.hidden ? closeInspector : drawerOpen() ? closeDrawer : undefined;
command({
  label: 'Close the menu or side panel',
  group: 'Canvas',
  keys: ['Escape'],
  when: () => !!closable(),
  key: () => closable()!(),
});
// 9: insert a picture from a file (like Excalidraw's image tool), in the middle of the view
const pickImage = Object.assign(document.createElement('input'), { type: 'file', accept: 'image/*', multiple: true });
pickImage.onchange = () => {
  for (const f of pickImage.files ?? []) addImage(f, f.name).catch(console.warn);
  pickImage.value = '';
};

// The hint teaches pan/zoom on the first launch in this browser, then gets out of the way; after that the launch tips
// (lib/help.ts) do the teaching.
const HINT_KEY = 'drawa:hint-seen',
  hint = $('#hint');
// a browser that has seen the hint isn't new: the tour starts by itself only for people who've never used Drawa here
const firstLaunch = !localStorage.getItem(HINT_KEY);
if (!firstLaunch) hint.remove();
/** Hide the empty-canvas hint once you start using the canvas; seen only if it was on screen (narrow screens, full
 *  view and a pinned sidebar hide it), so it comes back on a launch where it can be. */
let tipWaits = false; // the launch tip waits for the hint: shown under it, it would count as seen unread
const dismiss = () => {
  if (hint.classList.contains('gone')) return;
  if (hint.isConnected && hint.checkVisibility()) localStorage.setItem(HINT_KEY, '1');
  hint.classList.add('gone');
  if (tipWaits) showTip();
  tipWaits = false;
};
stage.addEventListener('wheel', dismiss, { once: true });
// capture: the canvas's own press handler (select.ts) stops the event before a bubbling listener would see it
stage.addEventListener('pointerdown', dismiss, { once: true, capture: true });
setTimeout(dismiss, 12000);

/* ---------- boot ---------- */
project.root = (await api<{ root: string }>('info')).root;
project.name = project.root.split('/').pop() || project.root;
document.title = `${project.name} · Drawa`;
$('#pname').textContent = project.name;
$('.brand').title = project.root; // the path: in the name's tooltip, the island stays small

// Models and skills / slash commands come from Claude itself (slow the first time: the server asks a fresh process).
api<typeof meta>('meta')
  .then(m => {
    Object.assign(meta, m);
    refreshModels(); // fills in every card's model picker, restored ones included
    for (const S of cards) seedInfo(S); // and every card's status line, if its own process hasn't reported yet
  })
  .catch(() => {});

await agentsReady; // which agents there are: cards restore with theirs, and the New session menu lists them
newSessionMenu();
startHandoff();
await restore(only ? onlyPart : undefined);
apply();
if (only) {
  if (only.startsWith('a:')) showAgent(only.slice(2), false); // a finished agent's window is off the canvas until asked for
  showOnly();
} else serveOwnTabs();
if (!only && nothingToWorkIn()) newSession({ here: items().length > 0 }); // a canvas with windows on it: stay where you were looking
if (!only) startHostRuns($('#bar-end')); // shown only once a host is configured
if (!only) startShare($('#bar-end')); // shown only while sharing or joined (Ctrl+K opens it otherwise)
document.fonts.ready.then(redraw); // card text reflow can shift edge anchors
onChange(saveSoon);
// server back after an outage (or a restart): pick the live streams and lists up again
onReconnect(() => {
  for (const S of cards) attach(S);
  loadTree();
  loadSessions();
});
loadTree();
loadSessions();
cur?.ta.focus({ preventScroll: true });
if (only) {
  // the tour, the hint and the tips are about the canvas
} else if (firstLaunch && tourDue()) {
  // the tour covers what the hint and the launch tip would say, so neither shows under it
  localStorage.setItem(HINT_KEY, '1');
  hint.remove();
  startTour();
} else if (hint.isConnected && !hint.classList.contains('gone') && hint.checkVisibility()) tipWaits = true;
else showTip();
