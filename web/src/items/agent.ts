// biome-ignore-all assist/source/organizeImports: import order here is evaluation order, which sets registration order (see CLAUDE.md)
// A window per sub-agent (each Agent/Task call a session makes, and each Workflow call): its task, its tool calls and text as they happen,
// a box to message it, and its result. The card keeps a compact row that opens the window. Live, the CLI tags a
// sub-agent's messages with the Agent call's id (parent_tool_use_id); on reload the server replays them from the
// sub-agent's own transcript with the same tag, so both paths end up in agentMsg(). A finished agent's window leaves
// the canvas by itself (unless you're using it); its row brings it back.
import { make, relPath, ICON, iconButton, toast, truncate } from '../lib/dom';
import { api, post, type SavedMessage } from '../lib/api';
import { persist } from '../lib/store';
import { md, enhance } from '../lib/markdown';
import { park, place, drop, nested, onCanvas } from '../canvas/core/items';
import { anchor, comeBack, handSpot, type Spot, spotOf } from '../canvas/core/placement';
import { AGENT_H, snapUp, W } from '../canvas/core/placegeom';
import { changed, world } from '../canvas/core/view';
import { makeWindow, winTitle } from '../canvas/core/window';
import { link, savedPos, forget, redraw } from '../canvas/graph/graph';
import { referable } from '../canvas/core/refs';
import { forgetAgent, reportAgent, reveal } from '../canvas/core/windows';
import { AgentState } from '../types/windows';
import { renderCard } from '../session/card/render';
import type { Session } from '../types/session';
import { send } from '../session/card/live';
import { toolArg, contentText, replay, rowStopped } from '../session/stream/stream';
import { canStop, who } from '../lib/agents';
import { isSend } from '../lib/sendkey';

interface Agent {
  call: string;
  S: Session;
  sid: string | null;
  el: HTMLElement;
  log: HTMLElement;
  state: HTMLElement;
  ta: HTMLTextAreaElement;
  res?: HTMLElement;
  type: string;
  prompt: string;
  result: string;
  done: boolean;
  bg: boolean;
  rows: Map<string, HTMLDetailsElement>;
  back?: () => void; // puts its window back where it was, while it's off the canvas
  moved?: boolean; // you dragged it somewhere: you're keeping it around
  t0: number;
  took?: number; // when it started (0: replayed, unknown) and how long it ran (ms, unset while running or with no start), for the Windows & Agents pane
}
const agents = new Map<string, Agent>(); // Agent call id -> its agent (kept after its window leaves, so the row can reopen it)
const ids = new Map<string, string>(); // Agent call id -> the agent's own id, which SendMessage addresses
const alias = new Map<string, string>(); // a SendMessage call that resumed an agent -> the Agent call it belongs to
const running = new Map<Session, Set<string>>(); // per card, its unfinished Agent calls (stopped when its process ends)
const lazy = new Set<string>(); // finished agents whose log the server didn't send: fetched when the window is opened
let filling = false; // that log arriving: old messages, not the agent working again
const CLIP = 20_000;
const MIN_H = 180; // its resize floor

/** Set a sub-agent window's state (running, background, done, stopped, failed): its tab's word, and its card's running count. */
function setState(a: Agent, s: AgentState) {
  a.el.dataset.state = s;
  const set = running.get(a.S) ?? running.set(a.S, new Set()).get(a.S)!;
  if (s === AgentState.Running || s === AgentState.Background) set.add(a.call);
  else set.delete(a.call);
  renderCard(a.S);
  // the Windows & Agents pane and the card's count (canvas/core/windows.ts)
  const finished = s === AgentState.Done || s === AgentState.Failed || s === AgentState.Stopped;
  reportAgent(a.call, {
    card: a.S.card,
    window: a.el,
    state: s,
    startedAt: a.t0,
    endedAt: finished && a.t0 && a.took !== undefined ? a.t0 + a.took : undefined,
    open: show => showAgent(a.call, show),
    // a foreground one stops with its session's interrupt
    stop: s === AgentState.Background && canStop(a.S.backend) ? () => stopAgent(a) : undefined,
  });
  a.state.textContent = s === AgentState.Background ? 'bg' : s;
  a.state.title = s === AgentState.Background ? 'Running in the background' : s[0].toUpperCase() + s.slice(1);
}
/** The message box: usable once the CLI has told us the agent's id (it arrives a moment after it starts). */
function syncBox(a: Agent, call: string) {
  const ready = ids.has(call);
  a.ta.disabled = !ready;
  // a foreground agent is part of its session's turn: the session only gets to relay once that turn (and so the agent) ends
  a.ta.placeholder = !ready
    ? 'Waiting for the agent to start…'
    : a.done
      ? 'Message the agent (resumes it), via its session'
      : a.bg
        ? 'Message the agent, via its session'
        : 'Message the agent (delivered once it finishes), via its session';
}
/** New entries go before the result, so a replayed log (which comes after its result) keeps its order. */
function add(a: Agent, el: HTMLElement) {
  if (a.res && el.classList.contains('md')) {
    a.res.remove();
    a.res = undefined;
  } // its own words arrived (replay): they end with the result
  a.log.insertBefore(el, a.res ?? null);
  if (!a.S.replaying && a.el.isConnected) a.log.scrollTop = a.log.scrollHeight; // one layout read per entry, not a loop
  return el;
}

/** The window for an Agent call (made on first use). Live calls open; replayed ones start collapsed (a long
 *  session can have dozens) unless the saved layout says otherwise. */
export function agentWindow(S: Session, call: string, inp: Record<string, any>, live: boolean): Agent {
  const have = agents.get(call);
  if (have) return have;
  const type = String(inp.subagent_type ?? 'agent'),
    prompt = String(inp.prompt ?? '');
  const saved = savedPos[`a:${call}`] as Spot | undefined;
  const state = make('span', 'm');
  const { el, head, body } = makeWindow({
    kind: 'agent',
    cls: 'anode',
    title: String(inp.description ?? type),
    minW: 300,
    minH: MIN_H,
    rect: { min: saved?.min ?? !live, ...comeBack(S.card, saved, W.L, AGENT_H) },
    actions: [
      iconButton(ICON.x, "Close window (the session's Agent row reopens it)", () => hideAgent(call), 'closebtn'),
    ],
  });
  el.dataset.id = `a:${call}`;
  anchor(el, S.card, saved?.hand);
  head.querySelector('.t')!.after(state);
  const log = body.appendChild(make('div', 'log alog'));
  log.setAttribute('role', 'log');
  const task = log.appendChild(make('details', 'atask')) as HTMLDetailsElement;
  task.appendChild(make('summary')).append(make('b', '', type), make('span', 'arg', prompt.split('\n')[0]));
  task.appendChild(make('div', 'io')).appendChild(make('pre', '', prompt)).dataset.l = 'Task';
  // talking to it: the CLI has no way to type into a sub-agent, so the session's Claude relays it (SendMessage)
  const ta = body.appendChild(make('div', 'abox')).appendChild(make('textarea'));
  if (type === 'workflow') ta.parentElement!.hidden = true; // SendMessage can't reach a workflow's agents
  ta.rows = 1;
  ta.setAttribute('aria-label', 'Message this agent');
  const a: Agent = {
    call,
    S,
    sid: S.sid,
    el,
    log,
    state,
    ta,
    type,
    prompt,
    result: '',
    done: false,
    bg: false,
    rows: new Map(),
    t0: live ? Date.now() : 0,
  };
  ta.onkeydown = async e => {
    e.stopPropagation(); // typing isn't a canvas shortcut
    if (!isSend(e)) return;
    e.preventDefault();
    const text = ta.value.trim(),
      id = ids.get(call);
    if (!text || !id || (a.sid && a.sid !== S.sid)) return;
    ta.value = '';
    // the card shows a short line (relayed() reads it back from the transcript too); Claude gets the instruction
    const ok = await send(S, relayLabel(winTitle(el), text), [
      { type: 'text', text: relayPrompt(id, winTitle(el), text) },
    ]);
    if (ok) add(a, make('div', 'me', text));
    else ta.value = text;
  };
  el.addEventListener('moved', () => {
    a.moved = true;
  });
  agents.set(call, a);
  setState(a, AgentState.Running);
  syncBox(a, call);
  link(S, el, 'agent');
  changed();
  return a;
}

/** A Workflow call's input in an Agent call's shape. Its name, description and phases come from the script's
 *  `export const meta = {…}` literal (read with patterns, not run), else from its name or scriptPath. */
export function workflowTask(inp: Record<string, any>) {
  const meta =
    /export\s+const\s+meta\s*=\s*\{(?:[^\n]*\}\s*;?\s*$|[\s\S]*?\n\})/m.exec(String(inp.script ?? ''))?.[0] ?? '';
  /** A string field (`key: '…'`) read from a workflow script's source, for its name and description. */
  const str = (key: string, src: string) =>
    new RegExp(`\\b${key}\\s*:\\s*(['"\`])((?:\\\\.|(?!\\1)[^\\\\])*)\\1`).exec(src)?.[2];
  const name =
    str('name', meta) ??
    inp.name ??
    String(inp.scriptPath ?? 'Workflow')
      .split(/[\\/]/)
      .pop()!
      .replace(/\.js$/, '');
  const description = str('description', meta) ?? '';
  const phases = [...meta.matchAll(/\{[^{}]*\btitle\s*:[^{}]*\}/g)].map(([p]) => {
    const detail = str('detail', p);
    return `- ${str('title', p)}${detail ? `: ${detail}` : ''}`;
  });
  // ponytail: the CLI streams no per-agent progress for a workflow (its agents' steps go to a journal.jsonl on disk),
  // so the window shows the plan and the final result; reading that journal would give live per-agent rows
  const prompt = [description, phases.length ? `Phases:\n${phases.join('\n')}` : ''].filter(Boolean).join('\n\n');
  return { subagent_type: 'workflow', description: String(name), prompt: prompt || String(inp.scriptPath ?? '') };
}

/** Take a finished sub-agent's window off the canvas for now; its row in the card brings it back. */
function hideAgent(call: string) {
  const a = agents.get(call);
  if (!a?.el.isConnected) return;
  forget(a.el);
  a.back = park(a.el); // parked, not removed: a group it's in keeps it for when its row brings it back
  changed();
}
/** A finished agent's window gives back the empty room under its log (never grows, so it can't overlap what's below),
 *  which the lane, Tidy and comeBack then see as its size. One layout read, outside replay. */
function fit(a: Agent) {
  if (a.S.replaying || !a.done || !onCanvas(a.el) || a.el.classList.contains('min')) return;
  // the log is flex:1, so its scrollHeight never drops below the room it's given: measure where its last row ends
  // (both offsets are from the same positioned parent, the window body), plus a little bottom padding
  const last = a.log.lastElementChild as HTMLElement | null,
    content = last ? last.offsetTop + last.offsetHeight - a.log.offsetTop + 8 : 0,
    need = Math.max(MIN_H, snapUp(a.el.offsetHeight - a.log.clientHeight + Math.min(content, a.log.scrollHeight)));
  if (need >= a.el.offsetHeight) return;
  a.el.style.height = `${need}px`;
  redraw();
  changed();
}
/** Finished while you're using its window (reading, typing, hovering, or you moved or pinned it): it stays. */
const inUse = (a: Agent) => !!a.ta.value.trim() || a.moved || !onCanvas(a.el) || a.el.matches(':hover, :focus-within');

/** The window title of the agent with this id (what SendMessage and hand-backs address), if it's one of ours. */
export function agentTitle(id: string) {
  for (const [call, aid] of ids)
    if (aid === id) {
      const a = agents.get(call);
      return a ? winTitle(a.el) : undefined;
    }
}
/** A card's sub-agents that haven't finished (foreground and background), oldest first. */
const runningAgents = (S: Session) => [...(running.get(S) ?? [])];

/** A card closed or cleared: its agents go with it (windows, and everything kept to reopen them). */
export function dropAgents(S: Session) {
  for (const [call, a] of agents) {
    if (a.S !== S) continue;
    if (a.el.dataset.id) savedPos[a.el.dataset.id] = spotOf(a.el); // a rebuild puts it back where it is now
    forget(a.el);
    a.el.remove();
    drop(a.el); // (a parked one too: its group lets go)
    agents.delete(call);
    forgetAgent(call);
    ids.delete(call);
    lazy.delete(call);
    for (const [k, c] of alias) if (c === call) alias.delete(k);
  }
  running.delete(S);
}
/** The card's process ended: agents still running can't finish any more. */
export function agentsStopped(S: Session) {
  const why = `Stopped: its session's ${who(S.backend)} process ended.`;
  for (const call of runningAgents(S)) {
    agentDone(call, why, AgentState.Stopped);
    rowStopped(S, call, why);
  } // its window and its row in the card
}

/** Stop a background agent by its id (what the CLI stops it by); false when that failed (said in a toast). The CLI
 *  then reports it stopped down the stream, which finishes its row and window. */
function stopAgent(agent: Agent): Promise<boolean> {
  const id = ids.get(agent.call);
  if (!id) return Promise.resolve(false);
  return post('stoptask', { cid: agent.S.cid, backend: agent.S.backend, task_id: id }).then(
    () => true,
    (error: Error) => {
      toast(`Couldn't stop the "${winTitle(agent.el)}" agent: ${error.message}`);
      return false;
    },
  );
}

/** The relay: what the card shows, and what its Claude is asked to do (SendMessage to the agent). */
const relayLabel = (title: string, text: string) => `To the "${title}" agent: ${text}`;
/** The message a card sends to relay what you typed in a sub-agent's box: Claude passes it on with SendMessage. */
const relayPrompt = (id: string, title: string, text: string) =>
  `Use SendMessage (to: '${id}') to pass this message to the "${title}" agent, word for word, then reply only "Relayed.":\n\n${text}`;
/** A relay instruction read back (transcripts, other tabs): the short line the card showed, or null. */
export function relayed(text: string) {
  const m =
    /^Use SendMessage \(to: '[^']+'\) to pass this message to the "(.+?)" agent, word for word, then reply only "Relayed\.":\n\n([\s\S]*)$/.exec(
      text,
    );
  return m ? relayLabel(m[1], m[2]) : null;
}

/** From the card's Agent row: bring its window into view (back onto the canvas if it left). A finished agent's log
 *  wasn't sent with the session (it can be long, and most are never opened): fetched the first time. `show` false:
 *  brought back without moving the view, for a caller that shows it itself. */
export function showAgent(call: string, show = true) {
  const a = agents.get(call);
  if (!a) return;
  const sid = a.sid ?? a.S.sid;
  if (lazy.delete(call) && sid) {
    api<SavedMessage[]>(`session?id=${sid}&agent=${encodeURIComponent(call)}`)
      .then(msgs => {
        filling = true;
        try {
          msgs.forEach(m => replay(a.S, m));
        } finally {
          filling = false;
        }
        fit(a);
      })
      .catch(() => {
        lazy.add(call);
        add(a, make('p', 'note', "Couldn't load what this agent did. Open it again to retry."));
      });
  }
  if (!a.el.isConnected) {
    // where it was when it left, or (its card moved since) back in the card's lane; worked out while it's still off
    // the canvas, so its old spot doesn't count as taken
    const kept = spotOf(a.el),
      to = comeBack(a.S.card, kept, kept.w, kept.h);
    (a.back ?? (() => world.append(a.el)))();
    a.back = undefined;
    if (onCanvas(a.el)) {
      place(a.el, to.x, to.y);
      anchor(a.el, a.S.card, kept.hand);
    }
    link(a.S, a.el, 'agent');
  }
  if (show) reveal(a.el); // on the canvas, in the sidebar or a tab inside its card
  fit(a);
  changed();
}

/** The agent's own id, from the CLI's task_started line (live) or its Agent result's "agentId: …" (replay). */
/** The Agent call that started the agent with this id (task notifications may name only the id). */
export function agentCall(id: string) {
  for (const [call, aid] of ids) if (aid === id) return call;
}
/** Learn a sub-agent's id (what SendMessage addresses); `later`: known only once it has finished. */
export function agentId(call: string, id: string, later = false) {
  ids.set(call, id);
  if (later) lazy.add(call);
  const a = agents.get(call);
  if (a) syncBox(a, call);
}
/** A SendMessage call: if it addresses one of our agents, what that agent says next belongs in its window. */
export function agentMessaged(call: string, to: string) {
  for (const [c, id] of ids) if (id === to) alias.set(call, c);
}

/** A SendMessage woke a finished agent (its result names the agent): it runs again, in the background, until a task
 *  notification reports back. Returns its Agent call, or nothing when it isn't ours or was already in the background. */
export function agentResumed(id: string) {
  const call = agentCall(id),
    agent = call ? agents.get(call) : undefined;
  if (!call || !agent || (!agent.done && agent.bg)) return;
  // its first messages can beat this result, and agentMsg has then already set it running, in the foreground
  if (agent.done) {
    agent.done = false;
    agent.t0 = agent.S.replaying ? 0 : Date.now(); // replayed: when it woke isn't known
    agent.took = undefined;
  }
  agent.bg = true;
  setState(agent, AgentState.Background);
  syncBox(agent, call);
  return call;
}

/** A message from inside a sub-agent: its text, tool calls and their results, in order. Returns the tool calls it
 *  made (for the session's Files and commands windows). */
export function agentMsg(parent: string, m: Record<string, any>) {
  // the CLI's message shape
  const call = agents.has(parent) ? parent : (alias.get(parent) ?? '');
  const a = agents.get(call),
    content = m.message?.content;
  if (!a || !Array.isArray(content)) return [];
  if (a.done && !a.S.replaying && !filling) {
    // resumed by a message: working again, so back on the canvas
    a.done = false;
    a.t0 = Date.now();
    setState(a, AgentState.Running);
    syncBox(a, call);
    if (!a.el.isConnected) showAgent(call);
  }
  const calls: { id: string; name: string; input: Record<string, any> }[] = [];
  for (const b of content) {
    if (m.type === 'assistant' && b.type === 'text' && b.text?.trim()) {
      const t = add(a, make('div', 'md'));
      t.innerHTML = md(b.text);
      enhance(t);
    } else if (m.type === 'assistant' && b.type === 'tool_use') {
      const d = add(a, make('details', 'tool run')) as HTMLDetailsElement;
      d.appendChild(make('summary')).append(
        make('b', '', b.name),
        make('span', 'arg', relPath(toolArg(b.input ?? {}))),
        make('span', 'st'),
      );
      a.rows.set(b.id, d);
      calls.push({ id: b.id, name: b.name, input: b.input ?? {} });
    } else if (b.type === 'tool_result') {
      const d = a.rows.get(b.tool_use_id);
      if (!d) continue;
      const t = contentText(b.content);
      d.classList.remove('run');
      if (b.is_error) {
        d.classList.add('bad');
        d.querySelector('.st')!.textContent = 'failed';
      }
      d.appendChild(make('div', 'io')).appendChild(make('pre', '', truncate(t, CLIP) || '(no output)')).dataset.l =
        b.is_error ? 'Error' : 'Output';
    }
  }
  return calls;
}

/** The Agent call went to the background (`end` Background), or finished: its result closes the log, and its window
 *  leaves the canvas (the card's row keeps the result and can bring the window back). */
export function agentDone(call: string, text: string, end: AgentState) {
  const a = agents.get(call);
  if (!a) return;
  if (end === AgentState.Background) {
    a.bg = true;
    syncBox(a, call);
    return setState(a, AgentState.Background);
  }
  a.result = text;
  a.done = true;
  if (a.t0) a.took = Date.now() - a.t0;
  a.log.querySelectorAll('details.run').forEach(d => d.classList.remove('run')); // nothing is still running inside it
  // its last words are the result; show it on its own only when they aren't there (yet, on replay) or it didn't finish
  if (end !== AgentState.Done || !a.log.querySelector(':scope > .md')) {
    a.res = a.log.appendChild(make('div', `md ares${end === AgentState.Failed ? ' bad' : ''}`));
    a.res.innerHTML = md(truncate(text, CLIP, '\n\n… (truncated)'));
    enhance(a.res);
  }
  setState(a, end);
  syncBox(a, call);
  if (!nested(a.el) && (a.S.replaying || !inUse(a)))
    hideAgent(call); // a tab inside its card stays there
  else fit(a);
}

// the saved layout keeps where each agent window on the canvas is; its content comes back from the transcript replay
// (the server sends each sub-agent's messages), and finished agents stay off the canvas. One you placed by hand is
// kept even while it's off the canvas, with `hand`, so its row reopens it there after a reload (comeBack); the card's
// spot isn't saved: a restore puts it back exactly, then anchors it to where the card is
persist(
  'agents',
  () => ({
    pos: Object.fromEntries(
      [...agents.values()].flatMap(({ el }) => {
        const { hand } = spotOf(el);
        return el.isConnected || hand ? [[el.dataset.id!, handSpot(el)]] : [];
      }),
    ),
  }),
  (v: { pos?: Record<string, Spot> }) => {
    Object.assign(savedPos, v.pos ?? {});
  },
  0,
);

referable('agent', {
  icon: '⧉',
  copy: el => [...agents.values()].find(x => x.el === el)?.result ?? '',
  content: el => {
    const a = [...agents.values()].find(x => x.el === el);
    if (!a) return { text: `Sub-agent "${winTitle(el)}"` };
    const text = `Sub-agent (${a.type}) "${winTitle(el)}" from my canvas.\n\nTask:\n${a.prompt}\n\nResult:\n${a.result || '(still running)'}`;
    return { text: truncate(text, CLIP) };
  },
});
