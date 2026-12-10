// The Windows & Agents pane (in the drawer, Alt+W): every card's windows and sub-agents, grouped by card, through the
// one controller (canvas/core/windows.ts). A window shows where it lives, with jump, pull in or pop out, and close; an
// agent shows its state and how long it ran, and opens its window. A filter searches across every card; each card's
// header (sticky while its rows scroll) folds the section and has Tidy, Pull all in, Pop all out and Close all. It redraws from
// onWindowsChange while it's showing.
import { closable, closeAll } from '../canvas/core/cardtabs';
import { docked, floating } from '../canvas/core/dock';
import { tidyCard } from '../canvas/core/tidy';
import { removeUndoably, titleOf } from '../canvas/core/window';
import {
  agentIn,
  agentsOf,
  cardsWithWindows,
  inside,
  onWindowsChange,
  popAllOut,
  popOut,
  pullAllIn,
  pullIn,
  reveal,
  running,
  windowsOf,
} from '../canvas/core/windows';
import { $, ICON, iconButton, LUCIDE, make, ping } from '../lib/dom';
import { searchBox } from '../lib/searchbox';
import { DrawerPane } from '../types/drawer';
import { type AgentReport, AgentState } from '../types/windows';
import { paneShown, toggleDrawer } from './drawer';

// agents whose stop was asked for and hasn't come down the stream yet: a redraw keeps their Stop button disabled
const stopping = new Set<HTMLElement>();
const list = $('#winlist'),
  box = $<HTMLInputElement>('#winfind');

// cards whose section you folded, by id; ponytail: forgotten on reload, save it if people fold for good
const folded = new Set<string>();

/** "42s", "3m", "1h 5m". */
const span = (ms: number) => {
  const seconds = Math.max(1, Math.round(ms / 1000));
  if (seconds < 60) return `${seconds}s`;
  const minutes = Math.round(seconds / 60);
  return minutes < 60 ? `${minutes}m` : `${Math.floor(minutes / 60)}h ${minutes % 60}m`;
};
/** How long a running agent has run; empty once it's done, or when that isn't known (replayed from a transcript):
 *  a finished agent's time is known only when this page saw it start, so none show one rather than some. */
const elapsed = (agent: AgentReport) => (agent.startedAt && running(agent) ? span(Date.now() - agent.startedAt) : '');
/** Where a window is, in words, when it isn't on the canvas (where windows are unless said otherwise). */
const where = (el: HTMLElement) => (inside(el) ? 'in card' : docked(el) ? 'sidebar' : floating(el) ? 'on screen' : '');

/** A running agent's icon: a pulsing dot, the one accent among the rows. */
const LIVE_DOT = '<svg viewBox="0 0 24 24" class="agent-live"><circle cx="12" cy="12" r="4"/></svg>';
const STATE_ICON: Record<AgentState, string> = {
  [AgentState.Running]: LIVE_DOT,
  [AgentState.Background]: LIVE_DOT,
  [AgentState.Done]: LUCIDE.check,
  [AgentState.Stopped]: LUCIDE.ban,
  [AgentState.Failed]: LUCIDE.circleX.replace('<svg', '<svg class="agent-failed"'),
};
/** An agent's state as an icon (this pane and the card's count menu, session/card/wincount.ts). */
export const agentIcon = (state: AgentState) => STATE_ICON[state];
/** An icon in a row's leading slot. */
const glyph = (icon: string) => {
  const slot = make('span', 'glyph');
  slot.innerHTML = icon;
  return slot;
};

/** ⇲ or ⇱: into its card, or back onto the canvas. */
function moveButton(el: HTMLElement) {
  return inside(el)
    ? iconButton(LUCIDE.popOut, 'Pop out onto the canvas', () => popOut(el), 'wmove')
    : iconButton(LUCIDE.pullIn, 'Pull into its card', () => pullIn(el, true), 'wmove');
}
/** Its own × (so Undo offers it back, and a kind that asks first still asks), else a plain removal with Undo. */
function close(el: HTMLElement) {
  const own = el.querySelector<HTMLElement>(':scope > .win-h .closebtn');
  if (own) own.click();
  else removeUndoably(el);
}

function windowRow(el: HTMLElement) {
  const row = make('div', 'wrow'),
    jump = make('button', 'wjump');
  jump.type = 'button';
  jump.append(
    glyph(LUCIDE.windows),
    make('span', 'label', titleOf(el) || 'Untitled'),
    make('small', 'where', where(el)),
  );
  jump.onclick = () => reveal(el);
  // data-win, not data-key: [data-key] draws a keyboard hint (chrome.css), which printed the id on every row
  row.dataset.win = el.dataset.id ?? '';
  const tools = make('span', 'wtools');
  tools.append(
    moveButton(el),
    iconButton(LUCIDE.x, 'Close it (Undo brings it back)', () => close(el), 'wclose'),
  );
  row.append(jump, tools);
  return row;
}
function agentRow(agent: AgentReport) {
  const row = make('div', 'wrow wagent'),
    jump = make('button', 'wjump'),
    time = make('small', 'since', elapsed(agent));
  row.dataset.state = agent.state;
  jump.type = 'button';
  jump.title = `${agent.state === AgentState.Background ? 'running in the background' : agent.state}. Open its window`;
  jump.append(glyph(agentIcon(agent.state)), make('span', 'label', titleOf(agent.window) || 'Agent'));
  jump.append(make('small', 'where', agent.state === AgentState.Background ? 'background' : agent.state), time);
  if (agent.startedAt && running(agent)) time.dataset.since = String(agent.startedAt);
  jump.onclick = () => agent.open();
  row.dataset.win = agent.window.dataset.id ?? '';
  row.append(jump);
  const tools = make('span', 'wtools');
  const { stop } = agent;
  if (stop) {
    const button = iconButton(ICON.stop, 'Stop this agent', () => {
      button.disabled = true;
      stopping.add(agent.window);
      void stop().then(stopped => {
        if (stopped) return;
        stopping.delete(agent.window);
        button.disabled = false;
      });
    });
    button.disabled = stopping.has(agent.window);
    tools.append(button);
  }
  if (agent.window.isConnected) tools.append(moveButton(agent.window));
  if (tools.childElementCount) row.append(tools);
  return row;
}

/** One card's section: its header and actions, then its windows and agents that match `query`. */
function section(card: HTMLElement, query: string) {
  const cardTitle = titleOf(card) || 'Session',
    matches = (title: string) => !query || `${cardTitle} ${title}`.toLowerCase().includes(query);
  const windows = windowsOf(card).filter(el => !agentIn(el) && matches(titleOf(el))),
    agents = agentsOf(card).filter(agent => matches(titleOf(agent.window)));
  if (!windows.length && !agents.length) return;
  const id = card.dataset.id ?? '',
    open = !!query || !folded.has(id), // a search shows every match, folded or not
    all = windowsOf(card),
    sectionEl = make('section', 'wcard'),
    head = sectionEl.appendChild(make('div', 'whead')),
    body = make('div', 'wbody'),
    fold = iconButton(
      ICON.open,
      open ? 'Fold this card' : 'Unfold this card',
      () => {
        if (open) folded.add(id);
        else folded.delete(id);
        render();
      },
      'wfold',
    ),
    name = make('button', 'wname', cardTitle);
  sectionEl.dataset.card = id;
  fold.setAttribute('aria-expanded', String(open));
  name.type = 'button';
  name.title = 'Show the card';
  name.onclick = () => reveal(card);
  const total = windows.length + agents.length,
    count = make('small', 'wtotal', String(total));
  count.title = `${total} window${total === 1 ? '' : 's'} and agent${total === 1 ? '' : 's'}`;
  head.append(fold, name, count);
  head.append(iconButton(LUCIDE.tidy, 'Tidy: line its windows up beside the card', () => tidyCard(card), 'wact'));
  if (all.some(el => !inside(el)))
    head.append(iconButton(LUCIDE.pullIn, 'Pull all its windows into the card', () => pullAllIn(card), 'wact'));
  if (all.some(inside))
    head.append(iconButton(LUCIDE.popOut, 'Pop all its windows out onto the canvas', () => popAllOut(card), 'wact'));
  if (closable(card).length)
    head.append(iconButton(LUCIDE.x, 'Close all its windows (Undo brings them back)', () => closeAll(card), 'wact'));
  body.hidden = !open;
  body.append(...windows.map(windowRow));
  if (agents.length) body.append(make('h4', '', 'Agents'), ...agents.map(agentRow));
  sectionEl.append(body);
  return sectionEl;
}

function render() {
  const query = box.value.trim().toLowerCase(),
    focusedKey = (document.activeElement as HTMLElement | null)?.closest<HTMLElement>('#winlist .wrow')?.dataset.win,
    sections = cardsWithWindows()
      .map(card => section(card, query))
      .filter(found => !!found);
  list.replaceChildren(
    ...(sections.length
      ? sections
      : [make('p', 'none', query ? 'Nothing matches.' : 'Windows and agents your sessions make are listed here.')]),
  );
  // drawn again while you were on a row: stay on it
  if (focusedKey) list.querySelector<HTMLElement>(`.wrow[data-win="${CSS.escape(focusedKey)}"] .wjump`)?.focus();
  tick();
}

// running agents' times count up while the pane shows them
let ticker = 0;
function tick() {
  clearInterval(ticker);
  if (!paneShown(DrawerPane.Windows) || !list.querySelector('[data-since]')) return;
  ticker = setInterval(() => {
    if (!paneShown(DrawerPane.Windows)) return clearInterval(ticker);
    for (const time of list.querySelectorAll<HTMLElement>('[data-since]'))
      time.textContent = span(Date.now() - Number(time.dataset.since));
  }, 1000);
}

/** Fill the pane (the drawer calls it each time the pane opens). */
export function loadWindowsPane() {
  render();
  return Promise.resolve();
}
/** Show the pane, at `card`'s section: the card's count on its tab opens it there. */
export function openWindowsPane(card?: HTMLElement) {
  if (!paneShown(DrawerPane.Windows)) toggleDrawer(DrawerPane.Windows);
  const at = card && list.querySelector<HTMLElement>(`.wcard[data-card="${CSS.escape(card.dataset.id ?? '')}"]`);
  if (!at) return;
  at.scrollIntoView({ block: 'nearest' });
  ping(at);
}

onWindowsChange(() => {
  for (const win of stopping) if (!agentIn(win)?.stop) stopping.delete(win); // it ended, or it's gone
  if (paneShown(DrawerPane.Windows)) render();
});
searchBox(box, {
  delayMs: 80,
  search: () => {
    render();
    return Promise.resolve(true);
  },
  results: list,
  rowSelector: '.wjump',
});
