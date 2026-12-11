import { installed, who } from '../../lib/agents';
import { make, toast } from '../../lib/dom';
import { save } from '../../lib/store';
import type { Session } from '../../types/session';
import { refreshFallbackPicker } from './backendpicker';
import { lastEffort, refreshGeneration, seedInfo } from './gen';
import { canUseFallback, getResetTime, includeHandover } from './handoverPolicy';
import { refreshModes } from './mode';
import { appendToLog, renderCard } from './render';

const CONTEXT_CHARS = 12_000;

/** Handover context is a bounded copy of visible conversation. Files stay in the same project folder. */
export function addHandoverContext(session: Session, content: string | object[], promptId: string) {
  if ((!session.switching && session.sid) || !session.segments?.length) return content;
  const context: string[] = [];
  let size = 0;
  for (let row = session.log.lastElementChild; row && size < CONTEXT_CHARS; row = row.previousElementSibling) {
    if (!(row instanceof HTMLElement) || row.dataset.uuid === promptId || row.matches('.failed')) continue;
    const role = row.matches('.me') ? 'User' : row.matches('.md') ? who(row.dataset.backend ?? session.backend) : '';
    if (!role) continue;
    const text = row.matches('.me') ? row.firstChild?.textContent : row.textContent;
    if (!text?.trim()) continue;
    const entry = `${role}: ${text.trim()}`;
    const tail = entry.length + size > CONTEXT_CHARS ? `…${entry.slice(-(CONTEXT_CHARS - size))}` : entry;
    context.push(tail);
    size += tail.length + 2;
  }
  const history = [
    'Use the earlier turns as context for the current user request. Inspect the checkout before changing files, since an earlier agent may have made partial changes.',
    ...context.reverse(),
  ].join('\n\n');
  if (typeof content === 'string') return includeHandover(content, history);
  const first = content[0] as { type?: string; text?: string } | undefined;
  const text = { type: 'text', text: includeHandover(first?.type === 'text' ? (first.text ?? '') : '', history) };
  return [text, ...content.slice(first?.type === 'text' ? 1 : 0)];
}

/** Loading or reselecting a model updates its controls in place, preserving the draft and references. */
export function selectBackend(session: Session, backend: string, model: string) {
  Object.assign(session, {
    backend,
    model,
    effort: lastEffort(backend),
    reportedModel: '',
    mode: session.mode === 'plan' ? 'plan' : 'default',
    confirmedMode: undefined,
    toolCount: 0,
    mcpTotal: 0,
    mcpConnected: 0,
    usageResetAt: undefined,
    usageUtil: undefined,
    weeklyResetAt: undefined,
    weeklyUtil: undefined,
    ctx: { used: 0, max: 0 },
    cost: 0,
  });
  session.ta.setAttribute('aria-label', `Message ${who(backend)}`);
  refreshGeneration(session);
  refreshModes(session);
  refreshFallbackPicker(session);
  seedInfo(session);
  renderCard(session);
}

/** Keep the assigned CLI until a confirmed quota rejection. No speculative failover on an ordinary error. */
export function handoverAfterLimit(session: Session, resetsAt: unknown, canSwitch: boolean, probeUnknown: boolean) {
  session.limitedUntil = getResetTime(resetsAt) ?? 0;
  const switched = canSwitch && switchToFallback(session, probeUnknown);
  if (!switched) save();
  return switched;
}

function switchToFallback(session: Session, probeUnknown = false) {
  const fallback = session.fallback;
  if (
    !fallback ||
    fallback.backend === session.backend ||
    !installed().some(agent => agent.name === fallback.backend) ||
    !(canUseFallback(session.standbyUntil) || (probeUnknown && session.standbyUntil === 0)) ||
    session.pending ||
    session.bg ||
    session.asks.size
  )
    return false;
  const previous = { backend: session.backend, model: session.model };
  if (session.sid) (session.segments ??= []).push({ ...previous, sid: session.sid });
  session.sid = null;
  session.stale = session.gen;
  session.switching = true;
  session.fallback = previous;
  session.standbyUntil = session.limitedUntil;
  session.limitedUntil = undefined;
  session.blocks = {};
  selectBackend(session, fallback.backend, fallback.model);
  appendToLog(
    session,
    make('p', 'note', `${who(previous.backend)} reached its usage limit. Continuing with ${who(fallback.backend)}.`),
  );
  save();
  return true;
}

export function canSendWithFallback(session: Session) {
  if (session.transferring || (session.fallback && (session.pending || session.bg || session.asks.size))) {
    toast('Wait for the current turn or background work to finish.');
    return false;
  }
  if (session.limitedUntil === undefined) return true;
  if (canUseFallback(session.limitedUntil)) {
    session.limitedUntil = undefined;
    return true;
  }
  if (switchToFallback(session) || session.limitedUntil === 0) return true;
  toast('The active model is at its usage limit. Try again after the reported reset.');
  return false;
}
