// Voice mode: talk to a card hands-free, like a live voice model. It listens; when you pause, what you said is sent
// like a typed message; the reply is spoken sentence by sentence as it's written (readaloud.ts), and when it's done
// it listens again. Start talking over a reply (Settings › Voice › Interrupt by talking) or press Esc to stop it and
// say something new; your words queue for the agent as a typed message would. An approval, a question or a plan is
// announced and waits for you on screen. The deck (voicedeck.ts) shows how it's going, wherever the card is. Say "stop voice mode" (or press its button) to end it.
// ponytail: approvals and questions are answered on screen; answering them by voice is the next step.

import { who } from '../../lib/agents';
import { ICON, iconButton, pressed, toast } from '../../lib/dom';
import { command } from '../../lib/keys';
import { prefs } from '../../lib/prefs';
import { type Hearing, hear, holdSpeech, hush, readable, speak } from '../../lib/speech';
import { type Overheard, watchForVoice } from '../../lib/speechlocal';
import { streamUnseen } from '../../lib/tabs';
import { typer } from '../../lib/typer';
import { type Session, SessionStopReason } from '../../types/session';
import { VoiceState } from '../../types/voice';
import { onConversationGone } from '../card/gone';
import { onStop } from '../card/notify';
import { cur } from '../card/session';
import { finishThenSend, showVoice, takeMicrophone, voiceOver } from './dictate';
import { beginReply, finishReply, quietReply, spokeReply } from './readaloud';
import { closeDeck, deckState, deckWords, openDeck } from './voicedeck';

// the mode has to be named: a bare "stop" is as likely meant for the agent ("stop, that's the wrong file")
const STOP_WORDS = /^(please )?(stop|end|exit|quit|turn off)( the)? (voice|listening|voice mode|listening mode)[.!]?$/i;
const MAX_EMPTY = 12; // listening turns in a row that heard nothing before voice mode ends by itself

let on:
  | {
      S: Session;
      state: VoiceState;
      turn?: { sentAt?: number };
      hearing?: Hearing;
      empty: number;
      unwatch?: () => void;
    }
  | undefined;
const buttons = new WeakMap<Session, HTMLButtonElement>();

/** Is voice mode on for this card? */
export const voiceModeOf = (S: Session) => on?.S === S;
/** Is it on for any card? */
export const voiceModeOn = () => !!on;

function set(state: VoiceState) {
  if (!on) return;
  on.state = state;
  showVoice(on.S, state);
  deckState(state);
  if (state !== VoiceState.Speaking) unwatch();
  else if (prefs().voiceBargeIn === 'on') void watch(on.S);
}

/** Stop listening for you to talk over the reply. */
function unwatch() {
  on?.unwatch?.();
  if (on) on.unwatch = undefined;
}

/** End voice mode, wherever it's on. */
export function endVoiceMode() {
  if (!on) return;
  const { S, hearing } = on;
  unwatch();
  on = undefined;
  streamUnseen(false);
  voiceOver();
  hearing?.abort();
  quietReply(S);
  hush();
  closeDeck();
  showVoice(S);
  const button = buttons.get(S);
  if (button) {
    pressed(button, false);
    button.title = 'Voice mode: talk and hear replies (Alt+Shift+V)';
  }
}

onConversationGone(S => {
  if (on?.S === S) endVoiceMode();
});
addEventListener('pagehide', endVoiceMode); // the card's other tab reads it again

/** Still on, for this card, and the card still open? Ends it when the card has gone. */
function still(S: Session) {
  if (on?.S !== S) return false;
  if (S.card.isConnected) return true;
  endVoiceMode();
  return false;
}

const WITH_YOU = [VoiceState.Downloading, VoiceState.Listening, VoiceState.Transcribing];
/** Is it busy with you (listening, or turning your words into text) rather than with the reply? */
const withYou = () => !!on && WITH_YOU.includes(on.state);

/** Listen for what you say next; `from`: you've started already, talking over the reply. */
async function listen(S: Session, from?: Overheard) {
  if (!still(S)) return from?.mic.close();
  unwatch();
  const turn: { sentAt?: number } = {};
  on!.turn = turn;
  const mine = () => still(S) && on!.turn === turn; // not ended, sent by hand or started again since
  set(VoiceState.Listening);
  const type = typer(S.ta);
  let said = '';
  const hearing = await hear({
    from,
    untilPause: true,
    onWords: (heard, interim) => {
      if (!mine()) return;
      said = `${heard} ${interim}`.trim();
      type(said);
      deckWords(said);
    },
    onState: state => mine() && set(state),
    wanted: mine,
    onEnd: error => {
      if (!mine()) return;
      on!.hearing = undefined;
      if (error) {
        toast(error);
        return endVoiceMode();
      }
      if (STOP_WORDS.test(said)) {
        type('');
        return endVoiceMode();
      }
      if (turn.sentAt) {
        // you pressed send: now the last word is in. Later, since a form ignores a submit from inside its own
        return void setTimeout(() => {
          if (!mine()) return;
          S.ta.form?.requestSubmit(); // sentByHand() carries on from there
          if (mine()) void listen(S); // the box was empty
        });
      }
      if (!said) {
        // nothing said: back to the reply if the agent is still working on it, else listen again
        if (S.pending && S.askedHere !== false) return thinking(S); // not another device's turn
        if (++on!.empty >= MAX_EMPTY) return endVoiceMode();
        return void listen(S);
      }
      on!.empty = 0;
      send(S);
    },
  });
  if (!mine()) return hearing?.abort();
  if (!hearing) return endVoiceMode();
  on!.hearing = hearing;
}

/** You pressed send while it was listening: finish the last word first, then send. False when there's nothing to
 *  wait for. */
export function finishVoice(S: Session) {
  if (!still(S) || !withYou() || !on!.turn || !on!.hearing) return false;
  return finishThenSend(on!.turn, on!.hearing, () => set(VoiceState.Transcribing));
}

/** You sent the box yourself while it was listening: drop that listening turn, or its pause would send the same
 *  words again. */
export function sentByHand(S: Session) {
  if (asking === S) {
    asking = undefined;
    if (still(S)) S.pending ? thinking(S) : couldNotSend(S);
    return;
  }
  if (!still(S) || !withYou() || !on!.turn) return;
  const { hearing } = on!;
  on!.turn = on!.hearing = undefined;
  hearing?.abort();
  if (S.pending) thinking(S);
  else void listen(S); // a shell command or /clear: no reply to wait for
}

/** The agent is working: read its reply as it streams, and let you talk over it. */
function thinking(S: Session) {
  set(VoiceState.Waiting);
  beginReply(S, () => {
    if (!still(S) || on!.state !== VoiceState.Waiting) return;
    set(VoiceState.Speaking);
  });
}

/** Talking over the reply stops it and listens: what you say next goes to the agent. */
async function watch(S: Session) {
  if (on!.unwatch) return;
  let over = false; // (the microphone opens a moment later: called off by then?)
  on!.unwatch = () => (over = true);
  const stop = await watchForVoice({ hold: holdSpeech, stop: said => interrupt(S, said) });
  if (over || !still(S)) stop?.();
  else on!.unwatch = stop ?? undefined;
}

/** Stop the reply and listen; `said`: you talked over it, and this is what was heard so far. */
function interrupt(S: Session, said?: Overheard) {
  if (!still(S) || on!.state !== VoiceState.Speaking) return said?.mic.close();
  if (said) on!.unwatch = undefined; // its microphone is still in use
  unwatch();
  quietReply(S);
  hush(); // an announcement or a summary isn't part of the reply: left playing, the microphone would hear it
  void listen(S, said);
}

let asking: Session | undefined; // a question about the message is on screen: it's sent or not once you answer
/** The box asks you something before it sends (composer.ts): neither listen nor say it wasn't sent meanwhile. */
export function askedFirst(S: Session) {
  if (!still(S)) return;
  asking = S;
  on!.turn = undefined;
  on!.hearing?.abort();
  on!.hearing = undefined;
  set(VoiceState.Waiting);
}
/** You said to wait: the message stays in the box. */
export function keptBack(S: Session) {
  if (asking !== S) return;
  asking = undefined;
  if (still(S)) couldNotSend(S);
}

/** Send what's in the box, as the send button would. */
function send(S: Session) {
  const before = S.pending;
  on!.turn = undefined; // this turn is done: sentByHand() is for sends that aren't ours
  S.ta.form?.requestSubmit();
  if (asking === S) return;
  if (S.pending > before) return thinking(S);
  couldNotSend(S); // the card can't take a message now
}

/** A message from the box didn't reach the agent, and is back in the box (composer.ts). In voice mode, say so and
 *  listen again, rather than wait for a reply that isn't coming. */
export function notSent(S: Session) {
  if (!still(S) || withYou() || S.pending) return; // another turn is still running: its reply is read as usual
  quietReply(S);
  couldNotSend(S);
}

let sorry = false; // saying so already (at a usage limit both send() and the composer notice)
function couldNotSend(S: Session) {
  if (sorry) return;
  sorry = true;
  set(VoiceState.Speaking);
  void speak("I couldn't send that. It's still in the message box.").then(() => {
    sorry = false;
    if (still(S) && !withYou()) void listen(S);
  });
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

onStop(async (S, reason, question) => {
  if (!still(S) || withYou()) return;
  const name = who(S.backend),
    spoke = spokeReply(S);
  await finishReply(S);
  if (!still(S) || withYou()) return;
  unwatch();
  if (S.askedHere === false) return void listen(S); // asked on another device: it reads that one
  const failed = reason === SessionStopReason.Failed;
  if (failed || reason === SessionStopReason.Done) {
    // a reply that said nothing aloud as it streamed (all code, say) is summed up from the screen
    if (failed || !spoke) {
      set(VoiceState.Speaking);
      await speak(failed ? `${name} hit an error. It's on screen.` : readable(lastReply(S)) || `${name} finished.`);
    }
    if (still(S) && !withYou()) void listen(S);
    return;
  }
  set(VoiceState.Speaking);
  await speak(
    reason === SessionStopReason.Plan
      ? `${name} has a plan ready for you to review.`
      : question
        ? `${name} has a question for you on screen.`
        : `${name} needs your approval on screen.`,
  );
  if (still(S) && !withYou()) thinking(S); // it carries on once you answer, and that reply is read too
});

async function start(S: Session) {
  takeMicrophone(S.cid);
  on = { S, state: VoiceState.Listening, empty: 0 };
  streamUnseen(true);
  const button = buttons.get(S);
  if (button) {
    pressed(button, true);
    button.title = 'End voice mode (Alt+Shift+V)';
  }
  openDeck(S, { skip: () => interrupt(S), end: endVoiceMode });
  if (S.pending) thinking(S);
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
  tip: '`Alt+Shift+V` starts voice mode: talk, and hear the reply as it’s written',
});
command({
  label: 'Interrupt the reply being read',
  group: 'Message box',
  keys: ['Escape'],
  anywhere: true,
  when: () => on?.state === VoiceState.Speaking,
  key: () => {
    if (on) interrupt(on.S);
  },
});
