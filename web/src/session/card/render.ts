// Drawing a card from its state: the header (title, model, context use), status classes and the
// message box's placeholder; and appending to its log, staying pinned to the bottom while you read there.
import { notify } from '../../canvas/core/windows';
import './session'; // entering here still loads the card module first, so sub-agent windows (items/agent.ts) register before cards, as they always have
import { copySidTip, installed, title, who } from '../../lib/agents';
import { make, phone } from '../../lib/dom';
import { sendCombo } from '../../lib/sendkey';
import { saveSoon } from '../../lib/store';
import type { Session } from '../../types/session';
import { VoiceState } from '../../types/voice';
import { refreshFallbackPicker, refreshProviderPicker } from './backendpicker';
import { contextUsed, modelName, renderInfo } from './gen';

export const atWork = (state?: string) => state === 'busy' || state === 'asking';
/** Is this line one a reload reads again (no transcript yet, so from the process's first line), of a session saved at
 *  rest? Its turns had ended by then: the saved state and its time stand. */
// `n` already counts the line being handled, so the last buffered one is n === backlog
export const seenBefore = (S: Session) =>
  S.backlog !== undefined && S.n <= S.backlog && (S.savedState === 'idle' || S.savedState === 'done');

/** Header, status classes and composer placeholder from the session's current state. */
export function renderCard(S: Session) {
  if (S.replaying) return; // once at the end instead
  refreshProviderPicker(S);
  refreshFallbackPicker(S);
  const busy = S.pending > 0 || S.bg > 0;
  const state = S.asks.size ? 'asking' : busy ? 'busy' : S.done ? 'done' : 'idle';
  const was = S.card.dataset.state;
  if (was !== state) {
    S.card.dataset.state = state;
    // since when, for the Sessions pane: not for a look at a finished one, nor for output from before the page attached
    if ((atWork(state) || (atWork(was) && !seenBefore(S))) && S.n >= (S.backlog ?? -1)) {
      const back = atWork(state) && atWork(S.savedState); // after a reload, still at it
      if (!back || !S.card.dataset.at) S.card.dataset.at = String(Date.now());
      if (!back || state === S.savedState) S.savedState = undefined;
    }
    saveSoon();
    notify(); // the Sessions pane sorts by it
  }
  const t = S.card.querySelector<HTMLElement>('.t')!;
  if (!t.isContentEditable) t.textContent = S.title; // being renamed: a busy card re-renders often, don't wipe what you type
  const m = S.card.querySelector<HTMLElement>('.win-h .m')!;
  // the model is in the picker under the message box; the tab names only the agent, once there's a choice
  m.textContent = installed().length > 1 ? title(S.backend) : '';
  const ctx = S.card.querySelector<HTMLElement>('.status .ctx')!,
    pct = contextUsed(S);
  ctx.hidden = !S.ctx.used;
  ctx.style.setProperty('--p', `${pct}%`);
  ctx.dataset.level = pct >= 80 ? 'high' : pct >= 60 ? 'mid' : '';
  // named: beside it, the usage rings show percentages too (a phone's sheet names it, and says what a tap does instead)
  ctx.replaceChildren(
    `${pct}%`,
    make('span', 'unit', ' context'),
    make('span', 'gloss', { high: ' nearly full', mid: ' filling up' }[ctx.dataset.level] ?? ''),
    make('span', 'act', 'Compact'),
  );
  ctx.setAttribute('aria-label', `Context ${pct}% used, Compact`);
  // The CLI reports an API-equivalent estimate even on a subscription, where it isn't billed: hover only, on the
  // meter because it's always shown (the tab's agent name is empty with one agent installed)
  const cost = !S.cost
    ? ''
    : S.backend === 'claude'
      ? `\nEstimated API-equivalent cost: $${S.cost.toFixed(2)} (not billed on a Claude subscription)`
      : `\nCost ${who(S.backend)} reports so far: $${S.cost.toFixed(2)}`;
  ctx.title = `Context: ${S.ctx.used.toLocaleString()} of ${S.ctx.max.toLocaleString()} tokens used. Click to write /compact (summarizes the conversation to free space).${cost}`;
  const sidBtn = S.card.querySelector<HTMLElement>('.win-h .sidbtn')!;
  sidBtn.hidden = !S.sid;
  if (S.sid) sidBtn.title = copySidTip(S.backend, S.sid);
  renderInfo(S);
  // the tab no longer names the model, so "Default model" in the picker says which one the process runs
  const fallback = S.modelSel?.querySelector<HTMLOptionElement>('option[value=""]');
  const fallbackText = S.reportedModel ? `Default · ${modelName(S)}` : 'Default model';
  // only on a change: renders run per stream event, and each write re-syncs an open picker's menu
  if (fallback && fallback.textContent !== fallbackText) fallback.textContent = fallbackText;
  S.log.classList.toggle('busy', S.pending > 0);
  S.log.setAttribute('aria-busy', String(S.pending > 0));
  S.stopBtn.hidden = !busy;
  if (!busy || (S.stopBtn.dataset.state === 'stopping' && !S.pending)) delete S.stopBtn.dataset.state; // what it stopped is over
  // with no turn running, what's left to stop is background agents: they end with the process (see composer.ts)
  S.stopBtn.title = S.stopBtn.dataset.state
    ? 'Stopping\u2026'
    : S.pending
      ? `Stop what ${who(S.backend)} is doing`
      : 'Stop its background agents';
  const voice = voiceHint(S);
  S.ta.placeholder = voice
    ? voice
    : busy && S.fallback
      ? `${who(S.backend)} is working. You can prepare the next prompt.`
      : busy
        ? phone.matches
          ? 'Type to queue a message'
          : `${who(S.backend)} is working. Type to queue a message.`
        : phone.matches
          ? `Message ${who(S.backend)}` // the rest would be cut off
          : `Message ${who(S.backend)}: / commands, @ files, ! shell · ${sendCombo()} sends`;
}

/** What the message box says while its voice is on (session/composer/dictate.ts sets `data-voice`). */
function voiceHint(S: Session) {
  const state = S.ta.form?.dataset.voice as VoiceState | undefined;
  if (state === VoiceState.Downloading) return 'Downloading speech\u2026';
  if (state === VoiceState.Listening) return 'Listening\u2026';
  if (state === VoiceState.Transcribing) return 'Turning what you said into text\u2026';
  if (state === VoiceState.Speaking) return 'Reading the reply aloud';
  if (state === VoiceState.Waiting) return `${who(S.backend)} is working. Voice mode reads its reply aloud.`;
  return '';
}

/* ---------- appending to the log ---------- */
/** Append to the log, staying pinned to the bottom if you were reading there. */
export function appendToLog<T extends HTMLElement>(S: Session, e: T): T {
  S.log.append(e);
  if (!S.replaying && S.atEnd) S.log.scrollTop = S.log.scrollHeight;
  return e;
}
/** Open at the latest message and stay there while the log settles: rows render at their real height only once
 *  they're on screen (content-visibility), and diagrams and pictures finish later, so one scroll to the bottom
 *  lands short. Stops early the moment you scroll or click in the log yourself. */
const SETTLE_MS = 4000;
/** Open at the latest message and stay there while the log settles (rows render late); your own scroll or click stops
 *  it. */
export function pinToBottom(S: Session) {
  const log = S.log,
    end = performance.now() + SETTLE_MS,
    yours = new AbortController();
  for (const t of ['wheel', 'pointerdown', 'touchstart', 'keydown'])
    log.addEventListener(t, () => yours.abort(), { passive: true, signal: yours.signal });
  /** Scroll to the bottom again each frame until the time is up or you take over. */
  const tick = () => {
    if (yours.signal.aborted || S.log !== log || performance.now() > end) return yours.abort();
    log.scrollTop = log.scrollHeight;
    requestAnimationFrame(tick);
  };
  tick();
}
/** Keep the log at its bottom when you're reading there (not while replaying). */
export const follow = (S: Session) => {
  if (!S.replaying && S.atEnd) S.log.scrollTop = S.log.scrollHeight;
};
