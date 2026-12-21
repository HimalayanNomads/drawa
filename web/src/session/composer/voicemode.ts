// Voice mode: talk to a card hands-free. It listens; when you pause, what you said is sent like a typed message;
// when the agent finishes, its reply is read aloud (code and tables are named, not read); then it listens again.
// An approval, a question or a plan is announced and waits for you on screen. Say "stop voice mode" (or press its
// button) to end it, and Escape skips a reply being read.
// ponytail: approvals and questions are answered on screen; answering them by voice is the next step. It doesn't
// listen while it speaks (the mic would hear the reply): Escape is how you cut in.

import { who } from '../../lib/agents';
import { ICON, iconButton, pressed, toast } from '../../lib/dom';
import { command } from '../../lib/keys';
import { type Hearing, hear, hush, readable, speak } from '../../lib/speech';
import { type Session, SessionStopReason } from '../../types/session';
import { VoiceState } from '../../types/voice';
import { onStop } from '../card/notify';
import { cur } from '../card/session';
import { showVoice, stopDictation, typer } from './dictate';

const STOP_WORDS = /^(please )?(stop|end|exit|quit|turn off)( voice| listening)?( mode)?[.!]?$/i;
const MAX_EMPTY = 12; // listening turns in a row that heard nothing before voice mode ends by itself

let on: { S: Session; state: VoiceState; hearing?: Hearing; empty: number } | undefined;
const buttons = new WeakMap<Session, HTMLButtonElement>();

/** Is voice mode on for this card? */
export const voiceModeOf = (S: Session) => on?.S === S;

function set(state: VoiceState) {
  if (!on) return;
  on.state = state;
  showVoice(on.S, state);
  const button = buttons.get(on.S);
  if (button) button.title = `Voice mode: ${state} (Alt+Shift+V to end)`;
}

/** End voice mode, wherever it's on. */
export function endVoiceMode() {
  if (!on) return;
  const { S, hearing } = on;
  on = undefined;
  hearing?.abort();
  hush();
  showVoice(S);
  const button = buttons.get(S);
  if (button) {
    pressed(button, false);
    button.title = 'Voice mode: talk and hear replies (Alt+Shift+V)';
  }
}

/** Still on, for this card, and the card still open? Ends it when the card has gone. */
function still(S: Session) {
  if (on?.S !== S) return false;
  if (S.card.isConnected) return true;
  endVoiceMode();
  return false;
}

async function listen(S: Session) {
  if (!still(S)) return;
  set(VoiceState.Listening);
  const type = typer(S.ta);
  let said = '';
  const hearing = await hear({
    untilPause: true,
    onWords: (heard, interim) => {
      said = `${heard} ${interim}`.trim();
      type(said);
    },
    onState: state => still(S) && set(state),
    onEnd: error => {
      if (!still(S)) return;
      on!.hearing = undefined;
      if (error) {
        toast(error);
        return endVoiceMode();
      }
      if (STOP_WORDS.test(said)) {
        type('');
        return endVoiceMode();
      }
      if (!said) {
        if (++on!.empty >= MAX_EMPTY) return endVoiceMode();
        return void listen(S);
      }
      on!.empty = 0;
      send(S);
    },
  });
  if (!hearing) return endVoiceMode();
  if (on?.S === S) on.hearing = hearing;
  else hearing.abort();
}

/** Send what's in the box, as the send button would. */
function send(S: Session) {
  const before = S.pending;
  S.ta.form?.requestSubmit();
  if (S.pending > before) return set(VoiceState.Waiting);
  // not sent (the card can't take a message now): say so, and listen again
  void say(S, "I couldn't send that. It's still in the message box.");
}

/** Read text aloud, then listen again if voice mode is still on for this card. */
async function say(S: Session, text: string, thenListen = true) {
  set(VoiceState.Speaking);
  await speak(text);
  if (!still(S) || on!.state !== VoiceState.Speaking) return;
  if (thenListen) void listen(S);
  else set(VoiceState.Waiting);
}

/** The last reply's text blocks: the Markdown at the end of the log, after the last tool call or message. */
function lastReply(S: Session): Element[] {
  const blocks: Element[] = [];
  for (let entry = S.log.lastElementChild; entry; entry = entry.previousElementSibling) {
    if (entry.matches('p.foot, p.note')) continue; // the turn's time and cost, notes
    if (!entry.matches('.md')) break;
    blocks.unshift(entry);
  }
  return blocks;
}

onStop((S, reason, question) => {
  if (!still(S) || on!.state !== VoiceState.Waiting) return;
  const name = who(S.backend);
  if (reason === SessionStopReason.Done) return void say(S, readable(lastReply(S)) || `${name} finished.`);
  const waits =
    reason === SessionStopReason.Plan
      ? `${name} has a plan ready for you to review.`
      : question
        ? `${name} has a question for you on screen.`
        : `${name} needs your approval on screen.`;
  void say(S, waits, false); // it carries on once you answer, and its reply is read then
});

async function start(S: Session) {
  endVoiceMode();
  stopDictation();
  on = { S, state: VoiceState.Listening, empty: 0 };
  const button = buttons.get(S);
  if (button) pressed(button, true);
  if (S.pending) set(VoiceState.Waiting);
  else await listen(S);
}

/** Turn voice mode on or off for a card. */
export function toggleVoiceMode(S: Session) {
  if (on?.S === S) endVoiceMode();
  else void start(S);
}

/** The voice mode button for a card's message box. */
export function voiceModeButton(S: Session) {
  const button = iconButton(
    ICON.voice,
    'Voice mode: talk and hear replies (Alt+Shift+V)',
    () => toggleVoiceMode(S),
    'voice',
  );
  button.setAttribute('aria-pressed', 'false');
  buttons.set(S, button);
  return button;
}

command({
  label: 'Voice mode: talk and hear replies',
  group: 'Message box',
  keys: ['Alt+Shift+KeyV'],
  anywhere: true,
  when: () => !!cur,
  run: () => cur && toggleVoiceMode(cur),
  tip: '`Alt+Shift+V` starts voice mode: talk, and hear the reply read aloud',
});
command({
  label: 'Skip the reply being read',
  group: 'Message box',
  keys: ['Escape'],
  anywhere: true,
  when: () => on?.state === VoiceState.Speaking,
  key: () => hush(),
});
