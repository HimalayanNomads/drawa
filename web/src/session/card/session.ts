// Session cards: each is a live Claude process on the server. You can type any time (messages queue while Claude
// or its agents work, like the terminal); output streams in continuously (stream.ts). Every tool call also lands on
// the graph. This module owns the card itself: creating, focusing, closing, and its header / status.
// Its types are types.ts, drawing it render.ts, how the canvas saves and references it saved.ts.
import { swallowNext } from '../../canvas/core/drag';
import { bringToFront, items, onCanvas, type Rect } from '../../canvas/core/items';
import { W } from '../../canvas/core/placegeom';
import { BARS, centerOn, spotAt, spotBeside } from '../../canvas/core/placement';
import { viewCenter } from '../../canvas/core/view';
import { expand, makeWindow, RENAME_TIP, toggleCollapse } from '../../canvas/core/window';
import { moveAllOut, reveal } from '../../canvas/core/windows';
import { bringBack, dropSession, redraw } from '../../canvas/graph/graph';
import { clearInk } from '../../canvas/ink/stroke';
import { dropAgents } from '../../items/agent';
import { dropPlans } from '../../items/plan/plan';
import { lastAgent, type Model, modesOf, who } from '../../lib/agents';
import { post } from '../../lib/api';
import {
  confirmBox,
  copyButton,
  EDITABLE,
  ICON,
  iconButton,
  make,
  perFrame,
  phone,
  ping,
  project,
  toast,
  uuid,
} from '../../lib/dom';
import { only } from '../../lib/only';
import { onSendKey } from '../../lib/sendkey';
import { save, saveSoon } from '../../lib/store';
import { composer } from '../composer/composer';
import { stopVoice } from '../composer/dictate';
import { keepImages } from '../composer/drafts';
import { tellOtherTab } from './alone';
import { lastEffort, lastModel, seedInfo } from './gen';
import { conversationGone } from './gone';
import { loadSessions, rememberHandover } from './history';
import { attach } from './live';
import { lastMode } from './mode';
import { addHostControls, canSendLocally } from './remote';
import { pinToBottom, renderCard } from './render';
import { unwatchTurns, watchTurns } from './turns';
import { windowCount } from './wincount';
import './saved'; // the cards' saved-layout slices, and what makes them removable and referable
import type { Session } from '../../types/session';
import { lookedAt } from './notify';

export const cards: Session[] = [];
const headerActions: ((session: Session) => HTMLElement)[] = [];
export const addSessionHeaderAction = (action: (session: Session) => HTMLElement) => headerActions.push(action);
export let cur: Session | undefined; // the focused card
/** Models and slash commands / skills, from Claude itself (GET /api/meta). */
/** Also carries tools/MCP counts and usage-window stats from a $0 `/usage` ask (see internal/live/meta.go): the
 *  same for every card (it's account-wide, not per-conversation), so a card's status line can show it before its
 *  own process has ever run (see gen.ts's seedInfo). */
export const meta: {
  models: Model[];
  commands: { name: string; description: string; argumentHint?: string }[];
  tools?: number;
  mcpTotal?: number;
  mcpConnected?: number;
  usageUtil?: number;
  usageResetAt?: number;
  weeklyUtil?: number;
  weeklyResetAt?: number;
} = { models: [], commands: [] };

/* ---------- the card ---------- */
function emptyState(S: Session) {
  const e = make('div', 'empty'),
    ul = make('ul'),
    chips = make('div', 'chips');
  const name = who(S.backend);
  e.append(make('h2', '', 'New session'), make('p', '', `${name} works in ${project.root}`));
  const tips: [string, string][] = [
    ['--edit', `Files ${name} reads or changes are listed in a Files window beside this card, changed files first.`],
    ['--run', 'Commands it runs collect in a commands window below the card (click its tab to see the output).'],
    [
      '--write',
      'Type / for skills and commands, @ to reference scratchpads, diagrams, plans, notes or files (or drop them on the message box).',
    ],
    [
      '--read',
      'Ask first by default. Change it per session in the message bar (Allow edits, Plan only, Allow everything).',
    ],
  ];
  for (const [color, text] of tips) {
    const li = make('li'),
      i = make('i');
    i.style.background = `var(${color})`;
    li.append(i, text);
    ul.append(li);
  }
  for (const q of ['Summarize this project', 'Map the main modules', 'Find TODOs and rough edges']) {
    const c = make('button', 'btn', q);
    c.type = 'button';
    c.onclick = () => {
      S.ta.value = q;
      S.ta.focus();
    };
    chips.append(c);
  }
  e.append(ul, chips);
  return e;
}

/** A new card goes in a free spot in the view (spotBeside with no source), panned to if it lands off screen. `here`
 *  (the card a reload makes when none was saved) takes the free spot without panning: the reload must leave the view
 *  where you saved it, or every reload of a canvas without a card would shift it and save the shift. */
export function newSession(opts: { rect?: Rect; cid?: string; backend?: string; here?: boolean } = {}) {
  const r = opts.rect ?? (opts.here ? spotInView(W.L, cardHeight()) : spotBeside(null, W.L, cardHeight())); // W.L: clamped to a phone's screen
  const close = iconButton(ICON.x, 'Close session', () => askClose(S), 'closebtn');
  // Claude Code's own resume list hides -p sessions, so this is how you open a card's session in a terminal
  const sidBtn = copyButton(() => S.sid ?? '', 'Copy session ID');
  sidBtn.classList.add('sidbtn');
  sidBtn.hidden = true;
  const {
    el: card,
    head,
    title,
    body,
  } = makeWindow({
    kind: 'session',
    cls: 'card',
    title: 'New session',
    rect: r,
    minW: 340,
    minH: 300,
    actions: [sidBtn, close],
  });
  head.prepend(make('span', 'dot'));
  title.after(make('span', 'held'), windowCount(card), make('span', 'm')); // its windows and agents, opening the Sessions list
  const log = make('div', 'log');
  log.setAttribute('role', 'log'); // a screen reader reads out what's added; aria-busy (renderCard) holds a streaming reply until it's whole
  log.setAttribute('aria-label', 'Conversation');
  // scrolled up to read: a way back to the latest message (appends while you're up there don't scroll, so it stays shown)
  const down = iconButton(
    ICON.open,
    'Scroll to the latest message',
    () => {
      S.atEnd = true;
      pinToBottom(S);
    },
    'tobottom',
  );
  down.hidden = true;
  // Scrolling up stops following new output at once (checked per event: a streaming frame would pull you back
  // first); scrolling back down to where the way-back button hides follows again. (Rows below render at their real
  // height only once on screen, so "the bottom" moves as you get there.) Content shrinking at the end also moves
  // scrollTop up, but leaves you at the bottom, so it re-follows on the next frame.
  let lastTop = 0,
    wentDown = false;
  /** After a scroll: following again once back at the bottom, and the way-back button only while scrolled up. */
  const settle = perFrame(() => {
    const left = log.scrollHeight - log.scrollTop - log.clientHeight;
    if (left < 4 || (wentDown && left < 200)) S.atEnd = true;
    down.hidden = left < 200;
  });
  log.addEventListener(
    'scroll',
    () => {
      wentDown = log.scrollTop > lastTop;
      if (log.scrollTop < lastTop - 1) S.atEnd = false;
      lastTop = log.scrollTop;
      settle();
    },
    { passive: true },
  );
  body.append(watchTurns(log), log, down);

  const S: Session = {
    cid: opts.cid ?? uuid(),
    sid: null,
    backend: opts.backend ?? lastAgent(),
    title: 'New session',
    reportedModel: '',
    model: '',
    effort: '',
    toolCount: 0,
    mcpTotal: 0,
    mcpConnected: 0,
    cost: 0,
    card,
    log,
    ta: null!,
    stopBtn: null!,
    atEnd: true,
    blocks: {},
    tools: {},
    pending: 0,
    bg: 0,
    queued: [],
    picked: false,
    mode: lastMode(),
    asks: new Set(),
    refs: [],
    images: [],
    sentRefs: new Set(),
    chips: null!,
    n: -1,
    ctx: { used: 0, max: 0 },
  };
  if (!(modesOf(S.backend)?.includes(S.mode) ?? true)) S.mode = 'default'; // e.g. Auto, which OpenCode doesn't have
  S.model = lastModel(S.backend); // restored cards set their own afterwards
  S.effort = lastEffort(S.backend); // the picker drops it if the model doesn't offer it
  sidBtn.before(...headerActions.map(action => action(S)));
  composer(S, body); // message box, reference chips, / and @ menu
  seedInfo(S); // tools/MCP/usage from the account-wide meta info, if it's already in by now
  card.dataset.id = S.cid; // what canvas tools call this card
  log.dataset.ink = `c:${S.cid}`; // drawing over the chat scrolls with it
  log.dataset.inkRows = ''; // and stays on the message it was drawn over (see canvas/ink/inkrows.ts)
  log.append(emptyState(S));
  cards.push(S);
  addHostControls(S);
  attach(); // the page's one stream reads this card too, from its process's first line once it starts

  card.addEventListener('rename', e => {
    S.title = (e as CustomEvent<string>).detail;
    renderCard(S);
    saveSoon();
  });
  card.addEventListener('owntab', () => stopVoice(S));
  const looked = () => {
    focus(S);
    look(S);
  };
  card.addEventListener('pointerdown', looked, true);
  card.addEventListener('focusin', looked);
  card.addEventListener('reveal', looked);
  // put away, the whole chip brings it back (a drag's closing click is swallowed in canvas/core/drag.ts)
  head.addEventListener('click', e => {
    if (!card.classList.contains('min') || e.shiftKey || e.ctrlKey || e.metaKey || title.isContentEditable) return;
    if ((e.target as Element).closest('button')) return;
    swallowNext('dblclick', 400); // a double-click's second half would fold or rename it
    toggleCollapse(card);
  });
  head.addEventListener('pointerenter', () => {
    if (card.classList.contains('min')) title.title = 'Click to bring it back, with its windows';
  });
  card.addEventListener('collapse', e => {
    if (e.target !== card) return; // a window inside it
    // put away is dealt with, but undoing that hasn't looked at it
    const min = (e as CustomEvent<boolean>).detail,
      news = min ? undefined : S.foldedNews;
    S.foldedNews = min ? S.news : undefined;
    if (min || news) S.news = news;
    if (!min) title.title = RENAME_TIP; // the pointer may still be on it, so no pointerenter to say so
    renderCard(S);
  });
  // a waiting permission prompt answers to Enter / Esc from the card, but never from a control of the card's own:
  // Enter on Stop or a dropdown must not allow a command, Esc in the message box only leaves it
  card.addEventListener(
    'keydown',
    e => {
      const open = S.log.querySelector<HTMLElement>('.ask.perm:not(.done)'),
        t = e.target as Element;
      if (!open || t.closest('.cmds, .pnode, .wpane')) return; // (nor from a window inside the card)
      const control = t.closest(`${EDITABLE}, button, a[href], [role=button]`);
      if (control && !open.contains(control)) return;
      if (e.key === 'Enter' && !e.shiftKey) {
        if (control) return; // the ask's own buttons (Deny, View diff...) do what they say
        e.preventDefault();
        e.stopPropagation();
        open.querySelector<HTMLButtonElement>('.btn.primary')!.click();
      } else if (e.key === 'Escape') {
        e.preventDefault();
        e.stopPropagation();
        open.querySelector<HTMLButtonElement>('.row .btn:not(.primary)')!.click();
      }
    },
    true,
  );
  new ResizeObserver(redraw).observe(card);

  focus(S);
  renderCard(S);
  if (!opts.rect) {
    if (!opts.here || phone.matches) centerOn(card, !opts.here);
    S.ta.focus({ preventScroll: true });
  }
  return S;
}

/** C / Shift+C: the next (or previous) session card: expanded, brought into view and focused. The message box
 *  isn't focused, so C keeps stepping; Enter starts typing in it. */
export function cycleCards(step: 1 | -1) {
  if (!cards.length) return;
  const S = cards[(cards.indexOf(cur!) + step + cards.length) % cards.length] ?? cards[0];
  expand(S.card);
  focus(S);
  look(S);
  if (onCanvas(S.card)) centerOn(S.card);
  else S.card.scrollIntoView({ block: 'nearest' }); // pinned to the sidebar
  ping(S.card);
}

/** Alt+J: the next session waiting on you, wherever it is (put away, in a collapsed group). */
export function nextWaiting() {
  const from = cards.indexOf(cur!) + 1,
    S = [...cards.slice(from), ...cards.slice(0, from)].find(s => s.asks.size);
  if (!S) return toast('No session needs you.');
  (document.activeElement as HTMLElement | null)?.blur(); // else you'd still be typing in the one you left
  reveal(S.card);
}

/** You've looked at this card: how its turn ended isn't news any more. */
function look(S: Session) {
  lookedAt(S);
  S.foldedNews = undefined;
  if (!S.news) return;
  S.news = undefined;
  renderCard(S);
}

/** Make a card the focused one (raised, marked, saved as the focus). */
export function focus(S: Session) {
  if (cur === S) return;
  cur?.card.classList.remove('focus');
  cur = S;
  S.card.classList.add('focus');
  bringToFront(S.card);
  saveSoon();
}

/** The card's ×: closing kills its process, so a card still working (a turn, a question for you, background agents) asks first. */
async function askClose(S: Session) {
  const work = [S.pending && 'a reply', S.asks.size && 'a question for you', S.bg && 'background agents'].filter(
    Boolean,
  );
  if (
    work.length &&
    !(await confirmBox(
      'Close this session?',
      `${who(S.backend)} is still working (${work.join(', ')}). Closing stops it; the conversation stays in History.`,
      'Close',
    ))
  )
    return;
  closeSession(S);
}

/** Nothing to work in: no session card, and no terminal (one is enough to start from, e.g. running an agent's own
 *  CLI in it). The canvas then makes a fresh session. */
export const nothingToWorkIn = () => !cards.length && !items('terminal').length;

/** Close a card: stop its process, take its windows and ink with it, and refresh History (a new card if it was the
 *  last). */
export function closeSession(S: Session) {
  conversationGone(S);
  rememberHandover(S);
  post('close', { cid: S.cid }).catch(() => {});
  moveAllOut(S.card); // the windows inside it stay, on the canvas beside where it was
  S.images = [];
  keepImages(S); // its draft's pictures
  bringBack(S.card); // what it made stays on the canvas
  dropSession(S);
  dropPlans(S);
  dropAgents(S);
  clearInk(S.log); // its ink goes with it, and its rows stop being watched
  unwatchTurns(S.log);
  S.card.remove();
  cards.splice(cards.indexOf(S), 1);
  attach(); // the page's stream stops reading it
  if (cur === S) cur = undefined;
  tellOtherTab({ cid: S.cid, ended: 'closed' });
  if (nothingToWorkIn() && !only) newSession();
  save();
  loadSessions();
}

/** /clear: a fresh conversation in this card. The CLI's own /clear does nothing in the mode the cards run it in,
 *  so the card's process is closed and its next message starts a new one; the old conversation stays in History.
 *  `elsewhere`: it was cleared in the card's other tab (alone.ts), which has closed the process. */
export async function clearSession(S: Session, elsewhere = false) {
  if (!elsewhere && !canSendLocally(S)) return;
  conversationGone(S);
  rememberHandover(S);
  S.stale = S.gen; // lines the old process still sends (a busy turn's tail, its exit) mustn't land in the cleared card
  S.log.replaceChildren(make('p', 'none', 'Clearing…')); // a send that's mid-way sees its bubble gone and stops (live.ts)
  if (!elsewhere) {
    await post('close', { cid: S.cid }).catch(() => {});
    tellOtherTab({ cid: S.cid, ended: 'cleared' });
  }
  moveAllOut(S.card); // that conversation's windows stay, on the canvas
  bringBack(S.card);
  dropSession(S); // its Files and commands windows belonged to that conversation
  dropPlans(S);
  dropAgents(S);
  clearInk(S.log);
  Object.assign(S, {
    sid: null,
    title: 'New session',
    cost: 0,
    news: undefined,
    pending: 0,
    bg: 0,
    blocks: {},
    tools: {},
    queued: [],
    picked: false,
    ctx: { used: 0, max: 0 },
    segments: undefined,
    switching: undefined,
    handedOff: undefined, // what a guest gives back, or a host wants back, isn't the new conversation
    handoff: undefined,
  });
  S.asks.clear();
  S.sentRefs.clear();
  S.log.replaceChildren(emptyState(S));
  renderCard(S);
  attach(); // read its next process from the start
  save();
  loadSessions();
}

onSendKey(() => cards.forEach(renderCard)); // the placeholder names the send key

/** A new card's height: on a phone, what fits between its toolbars. */
const cardHeight = () => (phone.matches ? Math.max(300, Math.min(608, innerHeight - 2 * BARS)) : 608);

/** The free spot nearest the middle of the view, without moving the view. */
function spotInView(width: number, height: number) {
  const center = viewCenter(),
    fitted = Math.min(width, innerWidth - 32);
  return spotAt({ x: center.x - fitted / 2, y: center.y - height / 2, w: fitted, h: height });
}
