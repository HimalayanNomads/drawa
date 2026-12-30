// The Sessions list (Alt+W, under its toolbar button): one line per session, the ones that need you first and the put
// away ones last, through the one controller (canvas/core/windows.ts). A session opens to its windows and sub-agents: a
// window shows where it lives, with jump, pull in or pop out, and close; an agent shows its state and how long it ran.
// Typing filters across every card. It redraws from onWindowsChange while it's showing.
import { closable, closeAll } from '../canvas/core/cardtabs';
import { docked, floating } from '../canvas/core/dock';
import { byIds, items } from '../canvas/core/items';
import { menuSection, openMenu } from '../canvas/core/menu';
import { tidyCard } from '../canvas/core/tidy';
import { onChange } from '../canvas/core/view';
import { removeUndoably, titleOf, toggleCollapse } from '../canvas/core/window';
import {
  agentIn,
  agentsOf,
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
import { lane } from '../canvas/graph/graph';
import { asOneUndoStep } from '../lib/actions';
import { $, button, ICON, iconButton, LUCIDE, make, notice, ping } from '../lib/dom';
import { keysOf } from '../lib/keys';
import { searchBox } from '../lib/searchbox';
import { type AgentReport, AgentState, SessionGroup } from '../types/windows';
import { age, folded, groupFor, leftOff, MARKS, span } from './sessionrow';

// agents whose stop was asked for and hasn't come down the stream yet: a redraw keeps their Stop button disabled
const stopping = new Set<HTMLElement>();
export const SESSIONS_KEYS = 'Alt+KeyW'; // the physical key: on a Mac, Alt+W types ∑
const pane = $('#windows'),
  paneButton = $('#btn-windows'),
  list = $('#winlist'),
  box = $<HTMLInputElement>('#winfind');

// cards whose windows you unfolded, by id; shortcut: forgotten on reload, save it if people unfold for good
const unfolded = new Set<string>();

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

function windowRow(el: HTMLElement, away: boolean) {
  const row = make('div', 'wrow'),
    jump = make('button', 'wjump');
  jump.type = 'button';
  jump.append(
    glyph(LUCIDE.windows),
    make('span', 'label', titleOf(el) || 'Untitled'),
    make('small', 'where', where(el)),
  );
  jump.onclick = () => {
    closeSessions(false);
    reveal(el);
  };
  // data-win, not data-key: [data-key] draws a keyboard hint (chrome.css), which printed the id on every row
  row.dataset.win = el.dataset.id ?? '';
  const tools = make('span', 'wtools');
  if (!away) tools.append(moveButton(el)); // put away, it goes where its session goes
  tools.append(iconButton(LUCIDE.x, 'Close it (Undo brings it back)', () => close(el), 'wclose'));
  row.append(jump, tools);
  return row;
}
function agentRow(agent: AgentReport, away: boolean) {
  const row = make('div', 'wrow wagent'),
    jump = make('button', 'wjump'),
    time = make('small', 'since', elapsed(agent));
  row.dataset.state = agent.state;
  jump.type = 'button';
  jump.title = `${agent.state === AgentState.Background ? 'running in the background' : agent.state}. Open its window`;
  jump.append(glyph(agentIcon(agent.state)), make('span', 'label', titleOf(agent.window) || 'Agent'));
  jump.append(make('small', 'where', agent.state === AgentState.Background ? 'background' : agent.state), time);
  if (agent.startedAt && running(agent)) time.dataset.since = String(agent.startedAt);
  jump.onclick = () => {
    closeSessions(false);
    agent.open();
  };
  row.dataset.win = agent.window.dataset.id ?? '';
  row.append(jump);
  const tools = make('span', 'wtools');
  const { stop } = agent;
  if (stop) {
    const stopIt = iconButton(ICON.stop, 'Stop this agent', () => {
      stopIt.disabled = true;
      stopping.add(agent.window);
      void stop().then(stopped => {
        if (stopped) return;
        stopping.delete(agent.window);
        stopIt.disabled = false;
      });
    });
    stopIt.disabled = stopping.has(agent.window);
    tools.append(stopIt);
  }
  if (agent.window.isConnected && !away) tools.append(moveButton(agent.window));
  if (tools.childElementCount) row.append(tools);
  return row;
}

// what a session's row doesn't show by itself: closing isn't one slip away from putting away
const MORE = 'Session actions';
menuSection(
  MORE,
  ([card]) => [
    ...(card.dataset.state === 'busy'
      ? [{ label: 'Stop', icon: ICON.stop, run: () => card.querySelector<HTMLElement>('.compose .stop')?.click() }]
      : []),
    { label: 'Close session', icon: LUCIDE.x, run: () => close(card) },
  ],
  true,
);

const windowsWord = (count: number) => (count === 1 ? 'window' : `${count} windows`);
/** Put these sessions away, or bring back the ones that are. */
function putAway(cards: HTMLElement[]) {
  if (!cards.length) return;
  const away = !folded(cards[0]);
  asOneUndoStep(() => cards.forEach(toggleCollapse));
  // no Ctrl+Z on a touch screen
  if (!away || matchMedia('(hover:hover)').matches) return;
  const said = notice(
    `${cards.length === 1 ? titleOf(cards[0]) || 'Session' : `${cards.length} sessions`} put away`,
    button('Undo', '', () => {
      said.remove();
      putAway(cards.filter(card => card.isConnected && folded(card))); // not Undo: you may have done more since
    }),
  );
  setTimeout(() => said.remove(), 6000);
}

/** One card's section: its header and actions, then its windows and agents that match `query`. */
function section(card: HTMLElement, query: string) {
  const cardTitle = titleOf(card) || 'Session',
    matches = (title: string) => !query || `${cardTitle} ${title}`.toLowerCase().includes(query);
  const windows = windowsOf(card).filter(el => !agentIn(el) && matches(titleOf(el))),
    agents = agentsOf(card).filter(agent => matches(titleOf(agent.window)));
  if (!windows.length && !agents.length && !matches('')) return;
  const id = card.dataset.id ?? '',
    open = !!query || unfolded.has(id), // a search shows every match, folded or not
    all = windowsOf(card),
    // what goes with it: the files and commands windows too, which the controller doesn't list
    goes = new Set([...all, ...(folded(card) ? items().filter(el => el.dataset.hiddenIn === id) : lane(card))]).size,
    sectionEl = make('section', 'wcard'),
    head = sectionEl.appendChild(make('div', 'whead')),
    body = make('div', 'wbody'),
    fold = iconButton(
      ICON.open,
      open ? 'Hide its windows and agents' : 'Show its windows and agents',
      () => {
        if (open) unfolded.delete(id);
        else unfolded.add(id);
        render();
      },
      'wfold',
    ),
    name = make('button', 'wname');
  const group = groupFor(card),
    total = windows.length + agents.length,
    mark = make('span', 'wmark'),
    left = leftOff(card);
  sectionEl.dataset.card = id;
  sectionEl.dataset.group = group;
  fold.setAttribute('aria-expanded', String(open));
  fold.hidden = !total;
  mark.innerHTML = `<svg viewBox="0 0 16 16" aria-hidden="true">${MARKS[group]}</svg>`;
  name.type = 'button';
  name.title = left ? `${group}: ${left}` : group;
  name.setAttribute('aria-label', [cardTitle, group, left].filter(Boolean).join(', '));
  name.onclick = () => {
    closeSessions(false);
    reveal(card);
  };
  name.append(mark, make('span', 'wtitle', cardTitle), make('span', 'wleft', left));
  const put = iconButton(
      folded(card) ? LUCIDE.back : LUCIDE.archive,
      folded(card)
        ? `Bring back${goes ? `, with its ${windowsWord(goes)}` : ''}`
        : `Put away: hides it${goes ? ` and its ${windowsWord(goes)}` : ''}, leaving a chip on the canvas`,
      () => putAway([card]),
      'wput',
    ),
    more = iconButton(
      ICON.more,
      `More for ${cardTitle}`,
      () => {
        const at = more.getBoundingClientRect();
        openMenu([card], at.left, at.bottom + 4, [MORE], more);
      },
      'wmore',
    ),
    acts = make('span', 'wacts'); // over the age, while you're on the row
  more.setAttribute('aria-haspopup', 'menu');
  more.setAttribute('aria-expanded', 'false');
  acts.append(fold, more);
  head.append(name, make('small', 'wage', age(card)), acts, put);
  const tools = make('div', 'wall'); // for all its windows at once: only with them in view
  tools.append(iconButton(LUCIDE.tidy, 'Tidy: line its windows up beside the card', () => tidyCard(card), 'wact'));
  if (all.some(el => !inside(el)))
    tools.append(iconButton(LUCIDE.pullIn, 'Pull all its windows into the card', () => pullAllIn(card), 'wact'));
  if (all.some(inside))
    tools.append(iconButton(LUCIDE.popOut, 'Pop all its windows out onto the canvas', () => popAllOut(card), 'wact'));
  if (closable(card).length)
    tools.append(iconButton(LUCIDE.x, 'Close all its windows (Undo brings them back)', () => closeAll(card), 'wact'));
  body.hidden = !open || !total;
  if (windows.length && !folded(card)) body.append(tools);
  body.append(...windows.map(el => windowRow(el, folded(card))));
  if (agents.length) body.append(make('h4', '', 'Agents'), ...agents.map(agent => agentRow(agent, folded(card))));
  sectionEl.append(body);
  return sectionEl;
}

const MANY = 8;
const sessionsNow = () =>
  items('session')
    .map(card => `${card.dataset.id} ${folded(card)} ${titleOf(card)}`)
    .join('|');
let drawn = '';
function render() {
  drawn = sessionsNow();
  const query = box.value.trim().toLowerCase(),
    focused = document.activeElement?.closest<HTMLElement>('#winlist button'),
    row = focused?.closest<HTMLElement>('.wrow')?.dataset.win,
    head = focused?.closest('.whead') && focused.closest<HTMLElement>('.wcard')?.dataset.card,
    headButton = ['wput', 'wmore', 'wfold', 'wname'].find(name => focused?.classList.contains(name)),
    cards = items('session'),
    rows = (group: SessionGroup) =>
      cards
        .filter(card => groupFor(card) === group)
        .map(card => section(card, query))
        .filter(found => !!found),
    current = Object.values(SessionGroup)
      .filter(group => group !== SessionGroup.PutAway)
      .flatMap(rows),
    away = rows(SessionGroup.PutAway),
    // several at once: what's finished or idle and still out (not a failed one: you haven't seen that yet)
    quiet = query
      ? []
      : cards.filter(card => [SessionGroup.Done, SessionGroup.Idle].includes(groupFor(card)) && !folded(card));
  // a box nobody needs for a few sessions: typing brings it (below)
  box.hidden = !query && document.activeElement !== box && cards.length <= MANY;
  const divider = make('div', 'waway');
  if (away.length) divider.append(make('h3', '', 'Put away'));
  if (quiet.length > 1) {
    const done = quiet.filter(card => groupFor(card) === SessionGroup.Done).length,
      what = done === quiet.length ? 'done' : done ? 'done or idle' : 'idle',
      all = button(`Put away ${quiet.length} ${what}`, 'wputall', () => putAway(quiet));
    all.title = `Puts away ${quiet.map(card => titleOf(card) || 'Session').join(', ')}. Undo brings them back`;
    divider.append(all);
  }
  list.replaceChildren(
    ...(current.length || away.length
      ? [...current, ...(divider.childElementCount ? [divider] : []), ...away]
      : [make('p', 'none', query ? 'Nothing matches.' : 'Your sessions are listed here.')]),
  );
  // drawn again while you were on a row: stay on it
  if (row) list.querySelector<HTMLElement>(`.wrow[data-win="${CSS.escape(row)}"] .wjump`)?.focus();
  else if (head) list.querySelector<HTMLElement>(`.wcard[data-card="${CSS.escape(head)}"] .${headButton}`)?.focus();
  if (focused && !list.contains(document.activeElement)) pane.focus({ preventScroll: true }); // its button is gone
  tick();
}

// times count up while the pane shows them, and a working session's last step follows it
let ticker = 0;
function tick() {
  clearInterval(ticker);
  if (!sessionsOpen() || !list.querySelector('.wcard')) return;
  ticker = setInterval(() => {
    if (!sessionsOpen()) return clearInterval(ticker);
    for (const time of list.querySelectorAll<HTMLElement>('[data-since]'))
      time.textContent = span(Date.now() - Number(time.dataset.since));
    const cards = byIds();
    for (const row of list.querySelectorAll<HTMLElement>('.wcard')) {
      const card = cards.get(row.dataset.card!);
      if (!card) continue;
      row.querySelector('.wage')!.textContent = age(card);
      if (card.dataset.state === 'busy') row.querySelector('.wleft')!.textContent = leftOff(card);
    }
  }, 1000);
}

export const sessionsOpen = () => !pane.hidden;
let returnFocus: Element | null = null; // what had focus before the list opened
export function toggleSessions() {
  if (sessionsOpen()) return closeSessions();
  returnFocus = document.activeElement;
  pane.hidden = false;
  paneButton.setAttribute('aria-expanded', 'true');
  render();
  pane.focus({ preventScroll: true });
}
/** `refocus` hands focus back to where it was, else its button; not when you're on your way to a card. */
export function closeSessions(refocus = true) {
  const had = pane.contains(document.activeElement);
  box.value = '';
  pane.hidden = true;
  paneButton.setAttribute('aria-expanded', 'false');
  if (!refocus || !had) return;
  const back = returnFocus !== document.body && returnFocus?.isConnected ? (returnFocus as HTMLElement) : paneButton;
  back.focus({ preventScroll: true });
}
paneButton.title += ` (${keysOf(SESSIONS_KEYS).join('+')})`;
paneButton.onclick = toggleSessions;
// a press elsewhere closes it, as a menu; its own ⋯ menu and Undo messages aren't elsewhere
addEventListener(
  'pointerdown',
  e => {
    const at = e.target as Element;
    if (sessionsOpen() && !at.closest('#windows, #btn-windows, .ctx-menu, .notices')) closeSessions(false);
  },
  true,
);
pane.addEventListener('keydown', e => {
  if (e.target === box || e.ctrlKey || e.metaKey || e.altKey) return;
  if (e.key === 'ArrowDown' && e.target === pane) {
    e.preventDefault();
    list.querySelector<HTMLElement>('.wname')?.focus();
  } else if (e.key.length === 1 && e.key !== ' ') {
    e.stopPropagation(); // a letter filters here, it isn't a canvas shortcut
    box.hidden = false;
    box.focus(); // and lands in the box
  }
});

/** Show the list, at `card`'s windows: the card's count on its tab opens it there. */
export function openWindowsPane(card?: HTMLElement) {
  if (card?.dataset.id) unfolded.add(card.dataset.id);
  if (sessionsOpen()) render();
  else toggleSessions();
  const at = card && list.querySelector<HTMLElement>(`.wcard[data-card="${CSS.escape(card.dataset.id ?? '')}"]`);
  if (!at) return;
  at.scrollIntoView({ block: 'nearest' });
  ping(at);
}

// how many sessions wait on you, on the toolbar's button: seen with the pane closed
const needs = paneButton.appendChild(make('span', 'needs'));
function countWaiting() {
  const count = items('session').filter(card => card.dataset.state === 'asking').length,
    text = count ? `${count} need${count === 1 ? 's' : ''} you` : '';
  if (needs.title === text) return;
  needs.title = text;
  needs.replaceChildren(
    ...(count ? [make('b', '', String(count)), make('span', '', text.slice(String(count).length))] : []),
  );
  paneButton.setAttribute('aria-label', text ? `Sessions, ${text}` : 'Sessions');
}

// a session opened, closed, renamed, folded or brought back since the last draw
onChange(viewOnly => {
  if (!viewOnly) countWaiting();
  if (!viewOnly && sessionsOpen() && sessionsNow() !== drawn) render();
});
onWindowsChange(() => {
  countWaiting();
  for (const win of stopping) if (!agentIn(win)?.stop) stopping.delete(win); // it ended, or it's gone
  if (sessionsOpen()) render();
});
searchBox(box, {
  delayMs: 80,
  search: () => {
    render();
    return Promise.resolve(true);
  },
  results: list,
  rowSelector: '.wname, .wjump',
});
