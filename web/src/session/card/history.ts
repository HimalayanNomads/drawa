// History: Claude Code's saved transcripts for this folder. Opening one puts its card (and its graph) on the canvas.

import { bulk, type Rect } from '../../canvas/core/items';
import { centerOn, rebuilding } from '../../canvas/core/placement';
import { reveal } from '../../canvas/core/windows';
import { dropSession, redraw } from '../../canvas/graph/graph';
import { clearInk } from '../../canvas/ink/stroke';
import { agentsStopped, dropAgents } from '../../items/agent';
import { dropPlans } from '../../items/plan/plan';
import { copySidTip, installed, title } from '../../lib/agents';
import { api, q, type SavedMessage, type SessionInfo } from '../../lib/api';
import { $, ago, button, copyButton, make, quietPings, toast } from '../../lib/dom';
import { enhanceMarked } from '../../lib/markdown';
import { searchBox } from '../../lib/searchbox';
import { persist, save } from '../../lib/store';
import { paneShown } from '../../panels/drawer';
import { DrawerPane } from '../../types/drawer';
import type { Session, SessionSegment } from '../../types/session';
import { replay } from '../stream/stream';
import { setEffort, setModel } from './gen';
import { setMode } from './mode';
import { pinToBottom, renderCard } from './render';
import { cards, newSession } from './session';

let saved: SessionInfo[] = []; // what the server answered for savedFor (all, newest first, when empty)
let savedFor = ''; // the query the list shows the answer to: the box can be ahead of it
let asked = ''; // the query the newest request was for: an answer to an older one is dropped

type RoutedHistory = Pick<
  Session,
  | 'sid'
  | 'backend'
  | 'model'
  | 'effort'
  | 'mode'
  | 'title'
  | 'fallback'
  | 'segments'
  | 'standbyUntil'
  | 'limitedUntil'
  | 'switching'
>;

const routedHistory = new Map<string, RoutedHistory>();
persist(
  'routedHistory',
  () => [...routedHistory.values()],
  (conversations: RoutedHistory[]) => {
    for (const conversation of conversations) {
      const first = conversation.segments?.[0];
      if (first) routedHistory.set(first.sid, conversation);
    }
  },
  0,
);

// Conversations about someone else's project (multiplayer): opened again from History, a card must not go on with one
// in this project, with this project's files.
type Elsewhere = Pick<Session, 'shared' | 'host' | 'offline'> & { sid: string };
const KEEP_ELSEWHERE = 300;
let elsewhere: Elsewhere[] = [];
persist(
  'elsewhere',
  () => elsewhere,
  (saved: Elsewhere[]) => {
    elsewhere = saved.filter(one => typeof one?.sid === 'string');
  },
  0,
);

/** Works on someone else's project, or on a copy of it (multiplayer). */
export const worksElsewhere = (S: Pick<Session, 'shared' | 'offline'>) => !!(S.shared || S.offline);

function rememberElsewhere({ sid, segments, shared, host, offline }: Session) {
  if (!worksElsewhere({ shared, offline })) return;
  const sids = [...(segments ?? []).map(segment => segment.sid), ...(sid ? [sid] : [])];
  elsewhere = [
    ...elsewhere.filter(one => !sids.includes(one.sid)),
    ...sids.map(id => ({ sid: id, shared, host, offline })),
  ].slice(-KEEP_ELSEWHERE);
}

function restoreElsewhere(S: Session, id: string) {
  const { shared, host, offline } = elsewhere.find(one => one.sid === id) ?? {};
  Object.assign(S, { shared, host, offline });
}

/** The CLIs retain the transcripts. Remember how to reopen them together from Drawa's History. */
export function rememberHandover(S: Session) {
  rememberElsewhere(S);
  const first = S.segments?.[0];
  if (!first) return;
  const { sid, backend, model, effort, mode, title, fallback, segments, standbyUntil, limitedUntil, switching } = S;
  routedHistory.set(first.sid, {
    sid,
    backend,
    model,
    effort,
    mode,
    title,
    fallback,
    segments: segments?.slice(),
    standbyUntil,
    limitedUntil,
    switching,
  });
}

function matchesConversation(conversation: Pick<Session, 'sid' | 'segments'>, id: string) {
  return conversation.sid === id || conversation.segments?.some(segment => segment.sid === id);
}

function routedConversation(id: string) {
  return cards.find(card => card.segments?.length && matchesConversation(card, id)) ?? savedRoutedConversation(id);
}

function savedRoutedConversation(id: string) {
  return [...routedHistory.values()].find(conversation => matchesConversation(conversation, id));
}

/** List this folder's saved conversations in the History panel (the open ones marked): the newest, or every one
 *  that matches the search box, by name or ID (the server searches them all, not only the newest). Skipped while the
 *  pane is closed: callers reload it after every turn, and a query left in the box would search everything each
 *  time. False when the list wasn't drawn for what the box holds (closed, failed, or a newer search took over). */
export async function loadSessions() {
  if (!paneShown(DrawerPane.History)) return false; // opening it loads it
  const query = findBox.value.trim();
  asked = query;
  let found: SessionInfo[];
  try {
    found = await api<SessionInfo[]>(query ? `sessions?q=${q(query)}` : 'sessions');
  } catch {
    return false;
  }
  if (query !== asked) return false;
  saved = found;
  savedFor = query;
  showSessions();
  return true;
}

/** The session ID the query could be: it as typed, or lowercased (a UUID copied in capitals), if that has the shape
 *  of some installed agent's IDs. */
function sessionIdIn(query: string) {
  const known = idShapes();
  return [query, query.toLowerCase()].find(id => known.some(shape => shape.test(id)));
}
const shapes = new Map<string, RegExp>(); // each agent's ID pattern, compiled once: the list redraws after every turn
/** The installed agents' session ID shapes. */
const idShapes = () =>
  installed().flatMap(agent => {
    if (!agent.sid) return [];
    if (!shapes.has(agent.sid)) shapes.set(agent.sid, new RegExp(agent.sid));
    return [shapes.get(agent.sid)!];
  });

/** Draw the list. An ID that matched nothing gets a row to continue it (another agent's, or one not listed). */
function showSessions() {
  const query = savedFor;
  const listed = new Set<RoutedHistory>();
  const rows = saved.flatMap<HTMLElement>(session => {
    const routed = routedConversation(session.id);
    if (routed && listed.has(routed)) return [];
    if (routed) listed.add(routed);
    return sessionRow(routed ? { ...session, title: routed.title } : session);
  });
  // after the matches, so Enter (which opens the first row) opens a match rather than asking for an ID that isn't one
  const id = sessionIdIn(query);
  if (id && !saved.some(session => session.id === id)) rows.push(continueRow(id));
  if (rows.length) return $('#sessions').replaceChildren(...rows);
  $('#sessions').replaceChildren(
    make(
      'p',
      'none',
      query
        ? 'No session matches. Paste a session ID to continue it.'
        : 'No saved sessions for this folder yet. Every session you start here is saved automatically.',
    ),
  );
}

/** One saved session: opens it on the canvas, with a button that copies its ID. */
function sessionRow(session: SessionInfo) {
  const open = make('button', `sess${cards.some(card => matchesConversation(card, session.id)) ? ' open' : ''}`),
    details = make('span', 'd');
  details.append(make('span', '', ago(session.mtime)));
  if (installed().length > 1) details.prepend(make('span', 'agent', title(session.backend ?? 'claude'))); // which agent's, once there's a choice
  open.append(make('span', 't', session.title), details);
  open.title = session.title;
  open.onclick = () => resume(session);
  const row = make('div', 'sessrow'); // the copy button beside the row's button, not inside it (no nested buttons)
  row.append(
    open,
    copyButton(() => session.id, copySidTip(session.backend ?? 'claude', session.id)),
  );
  return row;
}

/** A session ID typed or pasted that isn't in the list (older than its newest 50, or not listed yet). */
function continueRow(id: string) {
  const open = make('button', 'sess');
  open.append(make('span', 't', `Continue session ${id}`), make('span', 'd', 'Open it by its ID'));
  open.onclick = () => resumeById(id);
  return open;
}

/** The first thing you typed in a transcript, to name its card. Text in <tags> is the CLI's own (a slash command, a
 *  caveat), not something you typed, as the server's list skips it too. */
function firstPrompt(messages: SavedMessage[]) {
  for (const message of messages) {
    if (message.role !== 'user' || (message as { isMeta?: boolean }).isMeta) continue;
    const text =
      typeof message.content === 'string'
        ? message.content
        : message.content.find(block => block.type === 'text' && !block.text?.startsWith('<'))?.text;
    if (text?.trim() && !text.startsWith('<')) return text.trim();
  }
}

/** A session asked for by its ID, and the agent that had it. */
interface FoundSession {
  backend: string;
  messages: SavedMessage[];
}

/** Continue a session by its ID: each installed agent is asked for it, and the first that has it opens it.
 *  ponytail: only this folder's sessions (where each CLI keeps them); one from another project isn't found. */
async function resumeById(id: string) {
  const open = cards.find(card => card.sid === id);
  if (open) return resume({ id, title: open.title, backend: open.backend });
  const tries = installed().map(agent =>
    api<SavedMessage[]>(sessionPath(id, agent.name)).then(messages => {
      // empty: Codex's answer for another project's thread, nothing to continue
      if (!Array.isArray(messages) || !messages.length) throw new Error('missing');
      return { backend: agent.name, messages };
    }),
  );
  let found: FoundSession;
  try {
    found = await Promise.any(tries);
  } catch {
    return toast(`No saved session with the ID ${id} in this folder.`);
  }
  findBox.value = '';
  await resume({ id, title: firstPrompt(found.messages) ?? id, backend: found.backend }, undefined, {
    got: Promise.resolve(found.messages),
  });
}

const SEARCH_DELAY_MS = 200; // ask the server once typing pauses, not on every key
const findBox = $('#sessfind') as HTMLInputElement;
searchBox(findBox, { delayMs: SEARCH_DELAY_MS, search: loadSessions, results: $('#sessions'), rowSelector: '.sess' });

const SHOWN = 300; // messages put in the page when a session opens

/** "Show earlier messages": moves the off-page part in above, keeping what you're looking at in place. */
function earlier(log: HTMLElement, older: HTMLElement) {
  const b = button(`Show ${older.childElementCount} earlier entries`, 'earlier', () => {
    const fromBottom = log.scrollHeight - log.scrollTop;
    b.replaceWith(...older.childNodes);
    enhanceMarked(log);
    log.scrollTop = log.scrollHeight - fromBottom;
  });
  return b;
}

/** Open a saved session as a card. `at` restores a saved position (on reload) instead of placing a new one.
 *  Restoring many: `o.got` is its transcript, already being fetched, and `o.quiet` leaves saving to the caller. */
/** Where a saved session is read: the agent that ran it keeps it (Claude's transcripts are the default). */
export const sessionPath = (id: string, backend = 'claude') =>
  `session?id=${q(id)}${backend === 'claude' ? '' : `&backend=${q(backend)}`}`;

/** Open a saved conversation in a card (or bring its open card into view), replaying its transcript. */
export async function resume(
  s: { id: string; title: string; cid?: string; backend?: string; segments?: SessionSegment[] },
  at?: Rect,
  o: { got?: Promise<unknown>; quiet?: boolean; where?: Pick<Session, 'shared' | 'host' | 'offline'> } = {},
) {
  const open = cards.find(t => matchesConversation(t, s.id));
  if (open) {
    reveal(open.card);
    return;
  }
  const routed = !at && savedRoutedConversation(s.id);
  if (routed) {
    const S = newSession({ backend: routed.backend });
    const { model, effort, mode, ...conversation } = routed;
    Object.assign(S, { ...conversation, segments: routed.segments?.slice() });
    restoreElsewhere(S, s.id);
    setModel(S, model);
    setEffort(S, effort);
    setMode(S, mode, false);
    await fill(S, S.sid ? api(sessionPath(S.sid, S.backend)) : Promise.resolve([]), true);
    redraw();
    centerOn(S.card);
    save();
    loadSessions();
    return;
  }
  const backend = s.backend ?? 'claude';
  const blank =
    !at &&
    cards.find(
      t => !t.sid && !t.pending && !worksElsewhere(t) && t.backend === backend && t.log.querySelector('.empty'),
    );
  const S = blank || newSession(at ? { rect: at, cid: s.cid, backend } : { backend });
  S.sid = s.id;
  S.segments = s.segments;
  S.title = s.title.slice(0, 48);
  // before the wait for its transcript: a message sent meanwhile must go to the project the card works on
  if (o.where) Object.assign(S, { shared: o.where.shared, host: o.where.host, offline: o.where.offline });
  else if (!at) restoreElsewhere(S, s.id);
  await fill(S, o.got ?? api(sessionPath(s.id, backend)), !!(at && s.cid));
  redraw();
  if (!at) centerOn(S.card);
  if (o.quiet) return;
  save();
  loadSessions();
}

export function restoreSegments(S: Session) {
  return fill(S, Promise.resolve([]), true);
}

/** Lines of the card's process were dropped before this page read them (the stream said `_gap`): rebuild its log
 *  from the transcript. Rows the stream adds while it loads are kept after it (see fill). ponytail: a reply still
 *  streaming shows from its next message on; replaying the live buffer's open message too would need the server to
 *  send it along. A message completed during the fetch can show twice. */
export async function reload(S: Session) {
  const sid = S.sid;
  if (!sid) return;
  // its windows are made again from the spots kept here, exactly where they are now, not re-slotted in the lane
  await rebuilding(S.card, async () => {
    dropSession(S);
    dropPlans(S);
    dropAgents(S);
    clearInk(S.log);
    Object.assign(S, { blocks: {}, tools: {} });
    const asks = [...S.log.querySelectorAll('.ask:not(.done)')]; // still waiting on you: not in the transcript
    await fill(S, api(sessionPath(sid, S.backend)), false, asks);
  });
  redraw();
}

/** Put a transcript in the card. `restored`: a card reopened on reload, whose transcript may not be written yet.
 *  `keep`: rows to put back after it. */
async function fill(S: Session, fetched: Promise<unknown>, restored: boolean, keep: Element[] = []) {
  S.log.replaceChildren(make('p', 'none', 'Loading session…'));
  renderCard(S);
  let msgs: SavedMessage[] | undefined;
  const archived = Promise.all(
    (S.segments ?? []).map(async segment => ({
      segment,
      messages: await api<(SavedMessage & { uuid?: string })[]>(sessionPath(segment.sid, segment.backend))
        .then(messages =>
          segment.retriedPromptId
            ? messages.filter(message => message.role !== 'user' || message.uuid !== segment.retriedPromptId)
            : messages,
        )
        .catch(() => null),
    })),
  );
  try {
    const got = await fetched;
    if (Array.isArray(got)) msgs = got; // else an older server's 200 {missing: true}
  } catch (e) {
    const x = e as Error & { body?: { missing?: boolean }; status?: number };
    if (!x.body?.missing && x.status !== 404) {
      S.log.replaceChildren(make('div', 'err', `Could not load this session: ${x.message}`));
      return;
    }
  }
  if (!msgs && S.segments?.length) {
    msgs = [];
    if (restored) S.n = 0;
  }
  if (!msgs) {
    // no transcript yet
    // restored mid-way through its first reply: the CLI hasn't written the transcript yet, but the live process has
    // everything since it started (live.ts reads from line 0 when n is 0). ponytail: a dead process leaves it empty.
    if (restored) {
      S.log.replaceChildren();
      S.n = 0;
    } else
      S.log.replaceChildren(make('div', 'err', 'Could not load this session: its transcript isn\u2019t written yet.'));
    return;
  }
  const previous = await archived;
  // rows the live stream added while the transcript loaded (after the placeholder) are newer: they go after it, and
  // its replay mustn't take over their blocks still streaming
  const streamed = [...S.log.children].slice(1),
    streaming = S.blocks;
  S.log.replaceChildren();
  S.blocks = {};
  // one pass without layout reads (pinning to the bottom, pings, header updates), then settle once
  S.replaying = true;
  quietPings(true);
  bulk(true); // new windows (agents) get spots from one measurement of the canvas, not one per window
  const live = S.log,
    older = make('div') as HTMLDivElement;
  try {
    /** Is this message the main conversation's (not a sub-agent's)? */
    // long sessions: only the newest messages go into the page; older ones are still replayed (so the Files
    // window, terminal and plans are complete) but built off-page, and shown when you ask for them
    // sub-agents' messages (their ids, what they did) go to their windows, not the log: counted apart
    const own = (m: SavedMessage & { parent?: string }) => !m.parent;
    const main = msgs.filter(own),
      agents = msgs.filter(m => !own(m));
    agents.filter(m => (m as { aid?: string }).aid).forEach(m => replay(S, m)); // ids first: replayed SendMessage calls need them
    let olderCount =
      main.length + previous.reduce((total, entry) => total + (entry.messages?.filter(own).length ?? 0), 0) - SHOWN;
    const replayMain = (messages: SavedMessage[]) => {
      let cut = Math.min(messages.length, Math.max(0, olderCount));
      while (cut > 0 && cut < messages.length && messages[cut].role !== 'user') cut--;
      S.log = older;
      messages.slice(0, cut).forEach(m => replay(S, m));
      S.log = live;
      messages.slice(cut).forEach(m => replay(S, m));
      olderCount -= cut;
    };
    const active = { backend: S.backend, sid: S.sid, ctx: S.ctx };
    for (const { segment, messages } of previous) {
      const target = olderCount > 0 ? older : live;
      target.append(make('p', 'note', `Earlier turns with ${title(segment.backend)}`));
      if (!messages) {
        target.append(make('p', 'err', 'Could not load this part of the conversation.'));
        continue;
      }
      Object.assign(S, { backend: segment.backend, sid: segment.sid, ctx: { used: 0, max: 0 } });
      try {
        messages.filter(m => (m as { aid?: string }).aid).forEach(m => replay(S, m));
        replayMain(messages.filter(own));
        messages.filter(m => !own(m) && !(m as { aid?: string }).aid).forEach(m => replay(S, m));
      } finally {
        Object.assign(S, active);
      }
    }
    replayMain(main);
    agents.filter(m => !(m as { aid?: string }).aid).forEach(m => replay(S, m)); // after: their Agent calls made their windows
  } catch (e) {
    live.append(make('div', 'err', `Could not load all of this session: ${(e as Error).message}`));
  } finally {
    S.log = live;
    S.blocks = streaming;
    S.replaying = false;
    quietPings(false);
    bulk(false);
  }
  live.append(...keep, ...streamed);
  if (older.childElementCount) live.prepend(earlier(live, older));
  if (S.gone) agentsStopped(S); // the stream said so before the transcript arrived
  renderCard(S); // skipped while replaying: its state (a background agent still running) and header
  pinToBottom(S);
}
