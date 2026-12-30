// Voice typing: the message box's microphone button. Press it and talk; your words go into the box at the cursor
// (live, with the browser's engine), and you send as usual. Press it again, or Escape, to stop. One microphone at a
// time across the page: starting here stops voice mode or dictation elsewhere.

import { ICON, iconButton, pressed, toast } from '../../lib/dom';
import { command } from '../../lib/keys';
import { type Hearing, hear } from '../../lib/speech';
import type { Session } from '../../types/session';
import { VoiceState } from '../../types/voice';
import { onConversationGone } from '../card/gone';
import { renderCard } from '../card/render';
import { cur } from '../card/session';
import { endVoiceMode, finishVoice, sentByHand, voiceModeOf } from './voicemode';

let active: { S: Session; hearing?: Hearing; button: HTMLButtonElement; sent?: boolean; sentAt?: number } | undefined;
const buttons = new WeakMap<Session, HTMLButtonElement>();

/** Show a message box's voice state on its form (`data-voice`), which colors its border (session.css). */
export function showVoice(S: Session, state?: VoiceState) {
  const form = S.ta.form;
  if (!form) return;
  if (state) form.dataset.voice = state;
  else delete form.dataset.voice;
  renderCard(S); // the placeholder says it
}

/** Words typed into the box where the cursor was when listening started, replacing the last words each time:
 *  `type(words)` puts the latest guess there. */
export function typer(ta: HTMLTextAreaElement) {
  const before = ta.value.slice(0, ta.selectionStart),
    after = ta.value.slice(ta.selectionEnd),
    gap = before && !/\s$/.test(before) ? ' ' : '';
  return (words: string) => {
    const typed = words ? gap + words : '';
    ta.value = before + typed + after;
    const caret = before.length + typed.length;
    ta.setSelectionRange(caret, caret);
    ta.dispatchEvent(new Event('input')); // the box grows to fit, and the draft is saved (composer.ts)
  };
}

// a closed or cleared card's dictation is thrown away, not typed into a box that's gone or a conversation that ended
onConversationGone(S => {
  if (active?.S === S) drop();
});

/** Stop dictating and throw away what isn't in the box yet. */
function drop() {
  if (!active) return;
  const { S, hearing, button } = active;
  active.sent = true; // a hear() still waiting (a permission or language pack prompt) aborts when it returns
  active = undefined;
  hearing?.abort();
  pressed(button, false);
  showVoice(S);
}

/** Stop dictating, wherever it is; what was said so far still arrives. Not listening yet (the speech pack is still
 *  downloading): it's called off. */
export function stopDictation() {
  if (active?.hearing) active.hearing.stop();
  else drop();
}

const AGAIN_MS = 700; // a second press this long after the first sends what's there (sooner is a held or doubled key)

/** Stop a hearing whose words are to be sent once the last one is in: its onEnd does that when `turn.sentAt` is set.
 *  False when you've pressed send again, tired of waiting: send what's in the box. */
export function finishThenSend(turn: { sentAt?: number }, hearing: Hearing, waiting: () => void) {
  const now = performance.now();
  if (turn.sentAt) return now - turn.sentAt < AGAIN_MS;
  turn.sentAt = now;
  waiting();
  hearing.stop();
  return true;
}

/** Send was pressed: is the microphone still catching the last word? Then it's sent once that has arrived. */
export function finishSpeech(S: Session) {
  if (active?.S === S && active.hearing)
    return finishThenSend(active, active.hearing, () => showVoice(S, VoiceState.Transcribing));
  return finishVoice(S);
}

/** The box was just sent or emptied: stop listening for it, or the words heard so far would be typed right back in. */
export function boxSent(S: Session) {
  sentByHand(S);
  if (active?.S === S) drop();
}

async function start(S: Session, button: HTMLButtonElement) {
  stopDictation();
  endVoiceMode();
  const type = typer(S.ta),
    mine = { S, button } as NonNullable<typeof active>;
  active = mine;
  pressed(button, true);
  const hearing = await hear({
    untilPause: false,
    onWords: (heard, interim) => !mine.sent && type(`${heard} ${interim}`.trim()),
    onState: state => !mine.sent && showVoice(S, state),
    wanted: () => !mine.sent,
    onEnd: error => {
      if (mine.sent) return;
      if (error) toast(error);
      if (active === mine) active = undefined;
      pressed(button, false);
      showVoice(S);
      S.ta.focus();
      // later, since a form ignores a submit from inside its own
      if (mine.sentAt && !error) setTimeout(() => S.ta.form?.requestSubmit());
    },
  });
  if (mine.sent) return hearing?.abort();
  if (!hearing) {
    if (active === mine) drop();
    return;
  }
  mine.hearing = hearing;
}

/** Start or stop voice typing in a card's message box. */
export function toggleDictation(S: Session) {
  const button = buttons.get(S);
  if (!button) return;
  if (active?.S === S) stopDictation();
  else void start(S, button);
}

/** The microphone button for a card's message box. */
export function micButton(S: Session) {
  const button = iconButton(ICON.mic, 'Voice typing (Alt+V)', () => toggleDictation(S), 'voice');
  button.setAttribute('aria-pressed', 'false');
  buttons.set(S, button);
  return button;
}

command({
  label: 'Voice typing',
  group: 'Message box',
  keys: ['Alt+KeyV'],
  anywhere: true,
  when: () => !!cur && !voiceModeOf(cur),
  run: () => cur && toggleDictation(cur),
  tip: '`Alt+V` types what you say into the message box',
});
command({
  label: 'Stop voice typing',
  group: 'Message box',
  keys: ['Escape'],
  anywhere: true,
  when: () => !!active && !document.querySelector('dialog[open]'), // a prompt first asks something: Esc closes that
  key: () => stopDictation(),
});
