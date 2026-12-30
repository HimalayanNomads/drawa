// biome-ignore-all assist/source/organizeImports: import order here is evaluation order, which sets registration order (see CLAUDE.md)
// Rendering Claude's stream-json output into a card: text, thinking, tool calls and their results, sub-agent
// activity, background-agent notifications. Saved transcripts replay through the same path, so the graph rebuilds too.
import { sentHere, turnIsOurs } from '../../lib/sent';
import type { ContentBlock, SavedMessage } from '../../lib/api';
import { button, iconButton, LUCIDE, make, relPath, truncate } from '../../lib/dom';
import { save } from '../../lib/store';
import { md, enhance } from '../../lib/markdown';
import { touchedFile, ranCommand, settle, requestEnded, type Act } from '../../canvas/graph/graph';
import { change, settleChange, inFile, type Change } from '../../panels/diff';
import { loadTree, openInspector, inspecting } from '../../panels/files';
import { liveDiagrams } from '../../items/diagram';
import { showPlan, planResult, focusPlan } from '../../items/plan/plan';
import {
  agentWindow,
  workflowTask,
  agentMsg,
  agentDone,
  showAgent,
  agentId,
  agentCall,
  agentMessaged,
  agentResumed,
  relayed,
} from '../../items/agent';
import { endState, isInterrupt, resultState, resumedId } from '../../items/agentstate';
import { AgentState } from '../../types/windows';
import { appendToLog, follow, renderCard, seenBefore } from '../card/render';
import { promptBubble } from '../card/turns';
import { rewindButton } from '../card/rewind';
import { clearSession } from '../card/session';
import { SessionStopReason, TurnEnd, type Session, type ToolRow, type Block } from '../../types/session';
import { approval, askSettled, withdrawAsk } from './asks';
import { thumbnail } from '../composer/images';
import { notify, watching } from '../card/notify';
import { replayShell } from '../composer/shell';
import { setMode, modeRefused } from '../card/mode';
import { TASK_TOOLS, taskCall, taskResult } from './tasks';
import { loadSessions } from '../card/history';
import { cliNotice, handoff, report } from './notices';
import { groupArg, joinRun, settleGroup } from './toolgroups';
import { who, modesOf } from '../../lib/agents';
import { showItem } from '../../canvas/core/tools';
import { hideHandover } from '../card/handoverPolicy';
// what a refused tool call means in each mode, and what to do about it (shown under the turn)
const REFUSED =
  'It was refused. Switch this card to Allow edits, Auto or Allow everything and ask again to let it run.';
const DENIED_HOW: Record<string, string> = {
  auto: "Auto mode's safety check refused it without asking. Switch this card to Allow everything if you trust the task, or ask Claude to do it another way.",
  plan: 'Plan only changes nothing. Approve the plan, or switch this card to another mode.',
  default: REFUSED,
  acceptEdits: REFUSED,
  bypassPermissions: 'Refused even with Allow everything: a hook or a managed setting blocks it.',
};

// Claude's stream-json lines; loosely typed on purpose, the CLI owns the schema.
export type Msg = Record<string, any>;

/** A collapsible row in the log (a tool call, thinking): a title, an argument and a state in its summary. */
export function toolRow(cls: string, title: string) {
  const d = make('details', cls) as ToolRow,
    s = make('summary');
  s.append(make('b', '', title), make('span', 'arg'), make('span', 'st'));
  d.append(s);
  return d;
}
/** A tool call's main argument, for its row: the command, file, pattern, URL or prompt. */
export const toolArg = (i: Record<string, unknown>) =>
  String(i.command ?? i.file_path ?? i.pattern ?? i.url ?? i.query ?? i.description ?? i.prompt ?? '');
/** A tool result's content as plain text. */
export const contentText = (c: ContentBlock['content']) =>
  typeof c === 'string' ? c : (c ?? []).map(x => x.text ?? '').join('\n');
const ACTS: Record<string, Act> = {
  Read: 'read',
  Edit: 'edit',
  MultiEdit: 'edit',
  NotebookEdit: 'edit',
  Write: 'write',
  Bash: 'run',
};
/** Is this user message already on the card? */
function shown(S: Session, text: string, uuid?: string) {
  if (uuid && S.log.querySelector(`:scope > .me[data-uuid="${CSS.escape(uuid)}"]`)) return true;
  const last = [...S.log.querySelectorAll(':scope > .me')].pop();
  return !!last && (last.textContent ?? '').trim().startsWith(text.split(REFS)[0].trim()); // the bubble may add chips after the text
}
const REFS = '\n\nReferenced from my canvas:\n\n'; // what refs.ts toContent puts between a message and its references
/** A message you sent, read back from a transcript: what you typed, with its references' contents folded away. */
function sentBubble(text: string, uuid?: string) {
  const at = text.indexOf(REFS),
    b = promptBubble(at < 0 ? text : text.slice(0, at));
  if (uuid) b.dataset.uuid = uuid;
  if (at < 0) return b;
  const d = make('details', 'refdump');
  d.append(make('summary', '', 'Referenced from the canvas'), make('pre', '', text.slice(at + REFS.length)));
  b.append(d);
  return b;
}
/** The text inside the first <name> tag of an XML-ish string. */
const xmlTag = (xml: string, name: string) => xml.match(new RegExp(`<${name}>([\\s\\S]*?)</${name}>`))?.[1]?.trim();
/** The texts inside every <name> tag of an XML-ish string. */
const xmlTags = (xml: string, name: string) =>
  [...xml.matchAll(new RegExp(`<${name}>([\\s\\S]*?)</${name}>`, 'g'))].map(m => m[1].trim());

/** A tool call's effect on the graph (file nodes, terminal). Returns the diff block for edits. */
function wire(S: Session, id: string, name: string, inp: Record<string, any>): Change | undefined {
  const act = ACTS[name];
  if (act === 'run' && inp.command) ranCommand(S, id, inp.command, inp.description);
  else if (act && inp.file_path) {
    const file = relPath(inp.file_path);
    const c = act !== 'read' ? change(S, name, file, inp) : undefined;
    if (c && !S.replaying) inFile(c); // now, while the file still holds the old text (a Write's is gone once it runs)
    touchedFile(S, id, act, file, c);
    return c;
  }
}

/** A content block starts streaming: text, thinking or a tool call gets its element in the log. */
function startBlock(S: Session, i: number, b: ContentBlock) {
  if (b.type === 'text') {
    const el = appendToLog(S, make('div', 'md'));
    el.dataset.backend = S.backend;
    S.blocks[i] = { type: 'text', buf: '', el };
  } else if (b.type === 'thinking') {
    const d = appendToLog(S, toolRow('think run', 'Thinking'));
    d.open = true;
    S.blocks[i] = { type: 'thinking', buf: '', el: d.appendChild(make('div')), d };
  } else if (b.type === 'tool_use') {
    const act = ACTS[b.name ?? ''];
    const label = (b.name ?? 'Tool').replace(/^mcp__canvas__canvas_/, 'Canvas · '); // our own canvas tools read as such
    const d = appendToLog(
      S,
      toolRow(
        `tool run${act ? ` act-${act}` : ''}${b.name === 'Agent' || b.name === 'Task' || b.name === 'Workflow' ? ' agent' : ''}${b.name?.startsWith('mcp__canvas__') ? ' canvas' : ''}`,
        label,
      ),
    );
    if (!d.classList.contains('agent')) joinRun(d, b.name ?? 'Tool', label); // agents keep a row each: each has a window
    S.tools[b.id!] = d;
    S.blocks[i] = { type: 'tool_use', buf: '', d, name: b.name, id: b.id };
  }
}

type ToolListener = (S: Session, act: string | undefined, name: string, arg: string) => void;
const toolListeners: ToolListener[] = [];
/** `fn` runs as a card's agent starts using a tool: what kind of action it is, if one of ours, the tool's name and
 *  what it's used on. The voice deck shows it. */
export const onToolCall = (fn: ToolListener) => void toolListeners.push(fn);

type ReplyTextListener = (S: Session, block: Element, text: string, done: boolean, live: boolean) => void;
const replyTextListeners: ReplyTextListener[] = [];
/** `fn` runs as a card's reply text streams (not a sub-agent's): the whole Markdown of one text block so far, its
 *  element, and `done` once that block is complete. `live` is false for the backlog a (re)attach reads at once, which
 *  was written before this page was looking. Reading replies aloud as they're written uses it. */
export const onReplyText = (fn: ReplyTextListener) => void replyTextListeners.push(fn);
const replyText = (S: Session, k: Block, done: boolean) => {
  if (S.replaying) return;
  const live = S.n > (S.backlog ?? -1); // as graph.ts times rows: the backlog arrives all at once
  for (const fn of replyTextListeners) fn(S, k.el!, k.buf, done, live);
};

/** More of a streaming block arrived: buffered, and redrawn at most once a frame. */
function addDelta(S: Session, i: number, dl: { text?: string; thinking?: string; partial_json?: string }) {
  const k = S.blocks[i];
  if (!k) return;
  k.buf += dl.text ?? dl.thinking ?? dl.partial_json ?? '';
  if (k.type === 'text') replyText(S, k, false);
  if (k.raf) return; // one repaint per frame, however many deltas arrive
  if (k.type === 'thinking')
    k.raf = requestAnimationFrame(() => {
      k.raf = 0;
      k.el!.textContent = k.buf;
      follow(S);
    });
  else if (k.type === 'text')
    k.raf = requestAnimationFrame(() => {
      k.raf = 0;
      streamText(k);
      follow(S);
    });
}

/** Where the streamed text can be split for good: the last blank line after `from` that isn't inside a code
 *  fence. Everything before it is complete markdown blocks that won't change. (`from` is always outside a fence.) */
function safeCut(buf: string, from: number) {
  let cut = from,
    fence = false,
    i = from;
  while (i < buf.length) {
    const nl = buf.indexOf('\n', i);
    if (nl < 0) break;
    const line = buf.slice(i, nl);
    if (/^\s*(```|~~~)/.test(line)) fence = !fence;
    else if (!fence && !line.trim() && nl > from) cut = nl + 1;
    i = nl + 1;
  }
  return cut;
}

/** One frame of a streaming reply: complete blocks are rendered once and kept; only the unfinished tail is
 *  re-rendered. (Re-rendering the whole reply every frame made long replies slower the longer they got.)
 *  ponytail: blocks render separately while streaming (a loose list may show as two); stop() renders it whole. */
function streamText(k: Block) {
  k.done ??= 0;
  if (!k.tail) k.tail = k.el!.appendChild(make('div', 'tail'));
  const cut = safeCut(k.buf, k.done);
  if (cut > k.done) {
    k.tail.insertAdjacentHTML('beforebegin', md(k.buf.slice(k.done, cut)));
    k.done = cut;
  }
  k.tail.innerHTML = md(k.buf.slice(k.done));
  liveDiagrams(k.el!, k.buf);
}

/** A content block finished: text rendered for good, a tool call's input parsed and its row filled in. */
function endBlock(S: Session, i: number) {
  const k = S.blocks[i];
  if (!k) return;
  delete S.blocks[i];
  if (k.type === 'text') {
    cancelAnimationFrame(k.raf ?? 0);
    k.el!.innerHTML = md(k.buf);
    enhance(k.el!);
    replyText(S, k, true);
  } else if (k.type === 'thinking') {
    cancelAnimationFrame(k.raf ?? 0);
    if (!k.buf.trim()) return k.d!.remove();
    k.el!.textContent = k.buf;
    k.d!.classList.remove('run');
    k.d!.open = false;
    k.d!.querySelector('b')!.textContent = 'Thought';
  } else if (k.type === 'tool_use') {
    let inp: Record<string, any> = {};
    try {
      inp = JSON.parse(k.buf || '{}');
    } catch {}
    if (k.name === 'Workflow') inp = workflowTask(inp); // shown like an agent: its name, description and phases
    const d = k.d!;
    d.querySelector('.arg')!.textContent = relPath(toolArg(inp));
    const c = wire(S, k.id!, k.name ?? '', inp);
    if (TASK_TOOLS.has(k.name ?? '')) {
      d.classList.add('taskrow');
      d.querySelector('.arg')!.textContent = taskCall(S, k.id!, k.name!, inp); // the checklist above the message box shows the rest
    } else if (k.name === 'ExitPlanMode') {
      showPlan(S, k.id!, String(inp.plan ?? ''));
      d.querySelector('.arg')!.textContent = 'plan ready for review';
      const b = make('button', 'jump', 'Open plan');
      b.onclick = e => {
        e.preventDefault();
        focusPlan(S);
      };
      d.querySelector('.st')!.before(b);
    } else if (c) {
      d.chg = c;
      const j = make('button', 'jump', 'View diff');
      j.onclick = e => {
        e.preventDefault();
        openInspector(c.file, 'changes', c);
      };
      d.querySelector('.st')!.before(j);
    } else if (d.classList.contains('agent')) {
      // its work shows in its own window; the row stays compact and opens it
      agentWindow(S, k.id!, inp, !S.replaying);
      // (its window has a box for messaging the agent)
      d.querySelector('summary')!.append(iconButton(LUCIDE.windows, 'Open window', () => showAgent(k.id!), 'winbtn'));
    } else {
      if (k.name === 'SendMessage' && inp.to) agentMessaged(k.id!, String(inp.to)); // the agent's reply goes to its window
      // edits skip this: their diff is the input
      const io = d.appendChild(make('div', 'io'));
      if (ACTS[k.name ?? ''] === 'run' && inp.command) io.append(terminal(inp));
      else io.appendChild(make('pre', '', JSON.stringify(inp, null, 2))).dataset.l = 'Input';
    }
    const arg = d.querySelector('.arg')!.textContent ?? '';
    groupArg(d, arg);
    if (!S.replaying) for (const fn of toolListeners) fn(S, ACTS[k.name ?? ''], k.name ?? 'Tool', arg);
  }
}

/** A shell command's input as a terminal shows it: what it's for as a comment, then a prompt line (the output joins
 *  it when it comes). */
function terminal(input: Record<string, any>) {
  const pre = make('pre', 'term');
  if (input.description) pre.append(make('span', 'tcmd-note', `# ${input.description}\n`));
  pre.append(make('span', 'tcmd-p', '$ '), make('span', 'tcmd-cmd', String(input.command)));
  return pre;
}

/** A tool call's result: its row gets the output and its state, and the graph hears about it. */
function toolResult(S: Session, r: ContentBlock) {
  const d = S.tools[r.tool_use_id!];
  askSettled(S, r.tool_use_id!);
  const t = contentText(r.content);
  const aid = d?.classList.contains('agent') ? /(?:agentId|Task ID): ([\w-]+)/.exec(t)?.[1] : undefined;
  if (aid) agentId(r.tool_use_id!, aid); // what SendMessage addresses (live, task_started already said)
  if (d?.classList.contains('agent') && /^(Async agent launched|Workflow launched in background)/.test(t)) {
    // background agent: its row keeps running until a task-notification reports back
    d.classList.add('bg');
    d.querySelector('.st')!.textContent = 'background';
    agentDone(r.tool_use_id!, '', AgentState.Background);
    S.bg++;
    renderCard(S);
    return;
  }
  const woke = !r.is_error && resumedId(t);
  if (woke) rowResumed(S, agentResumed(woke));
  settle(r.tool_use_id!, !r.is_error, t);
  if (!r.is_error) taskResult(S, r.tool_use_id!, t);
  if (d?.querySelector('summary b')?.textContent === 'ExitPlanMode') planResult(S, !r.is_error);
  if (!d) return;
  d.classList.remove('run');
  if (r.is_error) {
    d.classList.add('bad');
    d.querySelector('.st')!.textContent = 'failed';
  }
  settleGroup(d);
  const out = d.classList.contains('agent') ? report(t) : t;
  if (d.classList.contains('agent')) agentDone(r.tool_use_id!, out, resultState(!!r.is_error, t)); // its window shows it too, then leaves
  const io = d.querySelector('.io') ?? d.appendChild(make('div', 'io'));
  const text = truncate(out, 20_000) || '(no output)',
    shell = io.querySelector('pre.term');
  if (shell)
    shell.append('\n\n', r.is_error ? make('span', 'tcmd-err', text) : text); // under its prompt, as a terminal shows it
  else
    io.appendChild(make('pre', '', text)).dataset.l = r.is_error
      ? 'Error'
      : d.classList.contains('agent')
        ? 'Result'
        : 'Output';
  const made =
    !r.is_error &&
    /^Canvas · (create|update|draw|redraw)$/.test(d.querySelector('summary b')?.textContent ?? '') &&
    idIn(t);
  if (made) {
    // it may have landed off-screen: the row takes you there
    const j = make('button', 'jump', 'Show');
    j.onclick = e => {
      e.preventDefault();
      showItem(made);
    };
    d.querySelector('.st')!.before(j);
  }
  if (d.chg) {
    settleChange(d.chg, !r.is_error);
    if (inspecting === d.chg.file) openInspector(d.chg.file); // refresh the open file
  }
}

/** The item's or drawing's id in a canvas tool's answer ({"id": …}). */
const idIn = (t: string): string | undefined => {
  try {
    return JSON.parse(t.split('\n')[0]).id; // what changed meanwhile may follow on its own line
  } catch {}
};

/** An Agent row whose agent can't report back any more (its session's Claude process ended): no longer running. */
export function rowStopped(S: Session, call: string, why: string) {
  const d = S.tools[call];
  if (!d || d.classList.contains('bad')) return;
  d.classList.remove('run', 'bg');
  d.classList.add('bad');
  d.querySelector('.st')!.textContent = 'stopped';
  const io = d.querySelector('.io') ?? d.appendChild(make('div', 'io'));
  io.appendChild(make('pre', '', why)).dataset.l = 'Result';
}

/** An Agent row whose agent a SendMessage woke (`call`, from agentResumed): running in the background again, so the
 *  task notification it sends when it's done finds it waiting. */
function rowResumed(S: Session, call: string | undefined) {
  const row = call && S.tools[call];
  if (!row) return;
  row.classList.remove('bad');
  row.classList.add('run', 'bg');
  row.querySelector('.st')!.textContent = 'background';
  S.bg++;
  renderCard(S);
}

/** A background agent finished: a <task-notification> message (transcripts), or a task_notification line (live). */
function notification(S: Session, xml: string) {
  const summary = xmlTag(xml, 'summary') ?? 'Background task finished';
  const status = xmlTag(xml, 'status') ?? '',
    text = xmlTag(xml, 'result') ?? summary;
  // match by the agents' ids too: a resumed agent reports under the SendMessage call that woke it, and the one sent
  // when a session ended lists every agent it stopped with no call id at all
  const calls = new Set([xmlTag(xml, 'tool-use-id'), ...xmlTags(xml, 'task-id').map(agentCall)]);
  let ours = false;
  for (const call of calls) if (call && finished(S, call, status, text, summary)) ours = true;
  if (!ours) {
    appendToLog(S, make('p', 'note', summary));
    renderCard(S);
  }
}
/** Returns whether it was a background agent still waiting on this. */
function finished(S: Session, call: string, status: string, text: string, summary: string) {
  const d = S.tools[call];
  if (!d?.classList.contains('bg')) return false; // not ours, or already reported (live lines and the transcript both say so)
  d.classList.remove('run', 'bg');
  d.querySelector('.st')!.textContent = status === 'completed' ? '' : status;
  agentDone(call, text, endState(status));
  const pre = (d.querySelector('.io') ?? d.appendChild(make('div', 'io'))).appendChild(make('pre', '', text));
  pre.dataset.l = 'Result';
  S.bg = Math.max(0, S.bg - 1);
  appendToLog(S, make('p', 'note', summary.split('\n')[0]));
  renderCard(S);
  return true;
}

/** Sub-agent activity (lines tagged with the Agent call that started it) goes into that agent's window; its file
 *  reads and commands still show in the session's Files and commands windows. */
function subagent(S: Session, parent: string, m: Msg) {
  if (m.type !== 'assistant' && m.type !== 'user') return;
  for (const c of agentMsg(parent, m)) wire(S, c.id, c.name, c.input);
  const content = m.message?.content;
  if (m.type === 'user' && Array.isArray(content))
    for (const b of content) {
      if (b.type !== 'tool_result') continue;
      askSettled(S, b.tool_use_id);
      settle(b.tool_use_id, !b.is_error, contentText(b.content));
    }
}

/** Context in use = everything sent to the model for this reply (fresh input + cache reads + cache writes). */
function usage(S: Session, u: Msg | undefined) {
  if (!u) return;
  S.ctx.used = (u.input_tokens ?? 0) + (u.cache_read_input_tokens ?? 0) + (u.cache_creation_input_tokens ?? 0);
  // until a result reports the real window: 1M if the model says so, or if we're already past 200k (can't exceed the window)
  if (!S.ctx.real) S.ctx.max = /\[1m\]/.test(S.reportedModel) || S.ctx.used > 200_000 ? 1_000_000 : 200_000;
  renderCard(S);
}

/** Handle one stream-json line from a card's agent: messages, streamed blocks, results, asks and system notices. */
export function handleMessage(S: Session, m: Msg) {
  if (m.session_id && m.session_id !== S.sid && !m.parent_tool_use_id) {
    S.sid = m.session_id;
    save();
  }
  if (m.parent_tool_use_id) return subagent(S, m.parent_tool_use_id, m);
  if (m.type === 'control_request' && m.request?.subtype === 'can_use_tool') return approval(S, m);
  if (m.type === 'control_cancel_request') return withdrawAsk(S, m.request_id);
  if (m.type === 'system' && m.subtype === 'status' && m.permissionMode) setMode(S, m.permissionMode, false);
  // an agent started (its id is what SendMessage addresses) or a background one finished
  if (m.type === 'system' && m.subtype === 'task_started' && !m.owned_by_subagent && m.tool_use_id)
    agentId(m.tool_use_id, m.task_id);
  if (m.type === 'system' && m.subtype === 'task_notification') {
    const call = S.tools[m.tool_use_id]?.classList.contains('agent') ? m.tool_use_id : agentCall(m.task_id ?? ''); // (resumed: see notification)
    if (call && S.tools[call])
      finished(
        S,
        call,
        m.status ?? '',
        m.summary ?? '',
        `Agent "${S.tools[call].querySelector('.arg')?.textContent ?? ''}" ${m.status ?? 'finished'}`,
      );
  }
  if (m.type === 'control_response' && m.response?.subtype === 'error') {
    appendToLog(S, make('div', 'err', `${who(S.backend)} refused: ${m.response.error}`));
    if (/permission mode/i.test(m.response.error ?? '')) modeRefused(S);
  }
  if (m.type === 'system' && m.subtype === 'init') {
    if (!S.pending) S.pending = 1; // a turn is starting (one the page didn't send, e.g. a background agent's report)
    S.reportedModel = m.model;
    S.toolCount = (m.tools ?? []).length;
    const mcps = m.mcp_servers ?? [];
    S.mcpTotal = mcps.length;
    S.mcpConnected = mcps.filter((s: Msg) => s.status === 'connected').length;
    renderCard(S);
  } else if (m.type === 'rate_limit_event') {
    const w = m.rate_limit_info?.unifiedWindows ?? {};
    S.usageResetAt = w.five_hour?.resetsAt;
    S.usageUtil = w.five_hour?.utilization;
    S.weeklyResetAt = w.seven_day?.resetsAt;
    S.weeklyUtil = w.seven_day?.utilization;
    renderCard(S);
  } else if (m.type === 'stream_event') {
    const e = m.event;
    if (e.type === 'message_start') {
      S.blocks = {};
      usage(S, e.message?.usage);
    } else if (e.type === 'content_block_start') startBlock(S, e.index, e.content_block);
    else if (e.type === 'content_block_delta') addDelta(S, e.index, e.delta);
    else if (e.type === 'content_block_stop') endBlock(S, e.index);
  } else if (m.type === 'user') {
    const c = m.message?.content;
    const text =
      typeof c === 'string'
        ? hideHandover(c)
        : Array.isArray(c)
          ? c
              .filter((b: ContentBlock) => b.type === 'text')
              .map((b: ContentBlock) => hideHandover(b.text ?? ''))
              .join('\n')
          : '';
    // a background task's report starts a turn of its own: its result mustn't un-queue a message Claude hasn't read
    if (text.startsWith('<task-notification>')) {
      notification(S, text);
      S.picked = true;
    } else if (isInterrupt(text)) stopped(S);
    // text the CLI adds itself (an agent's report, a skill's instructions): not something you typed. The live stream
    // flags it isSynthetic in newer CLIs (the transcript still says isMeta)
    else if ((m.isMeta || m.isSynthetic) && text) {
      if (!handoff(S, text)) cliNotice(S, text);
    } else if (text && handoff(S, text, false)) {
      /* an agent's report echoed from the queue, without isMeta */
    } else if (text) {
      // Claude picked up a message: ours (queued here), or one this page didn't send (restored card, another tab)
      const q = S.queued.shift();
      // is the reply this device's to read aloud? (S.picked: a turn is already under way)
      S.askedHere = turnIsOurs(S.picked && !!S.askedHere, sentHere(m.uuid, q?.dataset.uuid));
      if (q) q.classList.remove('queued');
      // (skipped when already shown: by its uuid when this page rendered it from the stream, else by text, since the
      // transcript writes it when queued but the stream echoes it only once Claude starts)
      else if (!shown(S, relayed(text) ?? text, m.uuid)) {
        S.log.querySelector('.empty')?.remove();
        const mine = appendToLog(S, promptBubble(relayed(text) ?? text));
        mine.dataset.uuid = m.uuid ?? '';
        rewindButton(S, mine, true);
      }
      S.picked = true;
    }
    if (Array.isArray(c)) for (const b of c) if (b.type === 'tool_result') toolResult(S, b);
  } else if (m.type === 'assistant' && m.message?.model === '<synthetic>') {
    // replies that don't come from the model (local slash commands like /model): whole, not streamed
    const text = (m.message.content ?? [])
      .filter((b: ContentBlock) => b.type === 'text')
      .map((b: ContentBlock) => b.text)
      .join('\n');
    if (text) {
      const el = appendToLog(S, make('div', 'md'));
      el.dataset.backend = S.backend;
      el.innerHTML = md(text);
      enhance(el);
    }
  } else if (m.type === 'error') {
    const e = appendToLog(S, make('div', 'err', m.text));
    // its saved conversation is gone (deleted, or never written): every resume would fail the same way
    if (S.sid && /No conversation found/i.test(m.text))
      e.append(
        ' ',
        button('Start a new conversation', '', () => clearSession(S)),
      );
  } else if (m.type === 'result') {
    const cut = m.subtype === 'error_during_execution', // you stopped it
      failed = m.is_error && !cut;
    if (failed) appendToLog(S, make('div', 'err', m.result || m.subtype));
    if (cut) stopped(S);
    const denied = [
      ...new Set<string>(
        (m.permission_denials ?? []).map((p: Msg) => {
          const i = p.tool_input ?? {},
            what = i.description ?? i.command ?? i.file_path ?? '';
          return what ? `${p.tool_name} (${String(what).slice(0, 60)})` : p.tool_name;
        }),
      ),
    ];
    // an agent that can't ask for approval at all (Antigravity): only a session started allowing everything runs these
    const modes = modesOf(S.backend),
      noAsk = modes && !modes.includes('acceptEdits');
    const how = noAsk
      ? `${who(S.backend)} can't ask for approval in Drawa, so it turned this down. ${modes.includes('bypassPermissions') ? 'Start a new session in Allow everything to let it run.' : 'Run it yourself, or use another agent.'}`
      : (DENIED_HOW[S.mode] ?? DENIED_HOW.default);
    // (the ask a stop cut off counts as denied too, but nobody refused it)
    if (denied.length && !cut) appendToLog(S, make('div', 'err', `Not allowed: ${denied.join(', ')}. ${how}`));
    // the model's real context window, when the CLI reports it
    const windows = Object.values(m.modelUsage ?? {})
      .map((u: any) => u?.contextWindow)
      .filter(Boolean) as number[];
    if (windows.length) {
      S.ctx.max = Math.max(...windows);
      S.ctx.real = true;
    }
    const turns = m.num_turns ?? 0;
    S.cost += m.total_cost_usd ?? 0;
    if (!seenBefore(S)) S.news = cut || watching(S) ? undefined : failed ? TurnEnd.Failed : TurnEnd.Done;
    const foot = appendToLog(
      S,
      make('p', 'foot', `${((m.duration_ms ?? 0) / 1000).toFixed(1)}s · ${turns} turn${turns === 1 ? '' : 's'}`),
    );
    foot.title =
      S.backend === 'claude'
        ? `Estimated API-equivalent cost: $${(m.total_cost_usd ?? 0).toFixed(4)} (not billed on a Claude subscription)`
        : `Cost ${who(S.backend)} reports for this turn: $${(m.total_cost_usd ?? 0).toFixed(4)}`;
    // a turn answers every message Claude picked up so far (queued ones can join a turn mid-way): only unread ones remain
    // local commands (/model, /cost...) finish without echoing the message back: the oldest queued one was it
    if (!S.picked) S.queued.shift()?.classList.remove('queued');
    S.picked = false;
    S.pending = S.queued.length;
    // with a fallback set, quotaReached (live.ts) notifies unless the fallback retries the turn
    if (!S.pending && !seenBefore(S) && !(m.usage_limit === true && S.fallback))
      notify(S, failed ? SessionStopReason.Failed : SessionStopReason.Done);
    if (!S.pending) {
      S.log.querySelectorAll('details.run:not(.bg)').forEach(d => d.classList.remove('run'));
      if (!S.bg) requestEnded(S);
    }
    renderCard(S);
    save();
    loadSessions();
    loadTree();
    if (!S.replaying) document.dispatchEvent(new Event('turnend'));
  }
}

/** Say once that you stopped the turn: the marker in the conversation and the turn's result both report it. */
function stopped(S: Session) {
  const last = S.log.lastElementChild;
  if (!last?.matches('.note.stopped')) appendToLog(S, make('p', 'note stopped', 'Stopped.'));
}

/** Rebuild a saved transcript through the same start/delta/stop path the live stream uses (so the graph rebuilds too). */
export function replay(
  S: Session,
  m: SavedMessage & { usage?: Msg; parent?: string; aid?: string; lazy?: boolean; isMeta?: boolean; uuid?: string },
) {
  if (m.aid) return agentId(m.parent!, m.aid, m.lazy); // a sub-agent's id (the server sends these first): what SendMessage addresses; lazy: its log comes when its window opens
  if (m.parent) return subagent(S, m.parent, { type: m.role, message: { content: m.content } }); // a sub-agent's own transcript
  if (m.usage) usage(S, m.usage); // the latest reply's token counts: the context meter works for reopened sessions too
  const blocks: ContentBlock[] =
    typeof m.content === 'string' ? [{ type: 'text', text: m.content }] : (m.content ?? []);
  if (m.role === 'user') {
    let sent: HTMLElement | undefined;
    for (const block of blocks) {
      const b = block.type === 'text' && block.text ? { ...block, text: hideHandover(block.text) } : block;
      if (b.type === 'tool_result') toolResult(S, b);
      else if (b.type === 'text' && b.text!.startsWith('<task-notification>')) notification(S, b.text!);
      else if (b.type === 'text' && isInterrupt(b.text!)) stopped(S);
      else if (b.type === 'text' && m.isMeta) {
        if (!handoff(S, b.text!)) cliNotice(S, b.text!);
      } // as live: an agent's report or a skill's instructions, not something you typed
      else if (b.type === 'text' && b.text!.startsWith('<bash-input>')) {
        const rest = replayShell(S, b.text!);
        if (rest) sent = appendToLog(S, promptBubble(rest));
      } else if (b.type === 'text' && !b.text!.startsWith('<')) {
        sent = appendToLog(S, sentBubble(relayed(b.text!) ?? b.text!, m.uuid));
        rewindButton(S, sent, true);
      } else if (b.type === 'image' && ((b as any).source?.data || (b as any).source?.url)) {
        // images you sent: thumbnails
        sent ??= appendToLog(S, promptBubble(''));
        const row = sent.querySelector('.refs.sent') ?? sent.appendChild(make('div', 'refs sent'));
        const src = (b as any).source; // the server sends a stored image's address instead of its base64
        row.append(
          thumbnail({
            type: src.media_type,
            data: src.data ?? '',
            url: src.url ?? `data:${src.media_type};base64,${src.data}`,
          }),
        );
      } else if (b.type === 'document') {
        sent ??= appendToLog(S, promptBubble(''));
        const row = sent.querySelector('.refs.sent') ?? sent.appendChild(make('div', 'refs sent'));
        const title = (b as any).title ?? 'document.pdf';
        const chip = make('span', 'chip');
        chip.dataset.kind = 'upload';
        const label = make('span', 'label', `▤ ${title}`);
        label.title = title;
        chip.append(label);
        row.append(chip);
      }
    }
  } else if (m.error) {
    appendToLog(S, make('div', 'err', blocks.map(b => b.text ?? '').join('\n'))); // as live
  } else {
    for (const b of blocks) {
      startBlock(S, 0, b);
      addDelta(S, 0, b.type === 'tool_use' ? { partial_json: JSON.stringify(b.input) } : b);
      endBlock(S, 0);
    }
  }
}
