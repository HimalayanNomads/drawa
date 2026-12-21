// Voice typing: the message box's microphone button. Press it and talk; your words go into the box at the cursor
// (live, with the browser's engine), and you send as usual. Press it again, or Escape, to stop. One microphone at a
// time across the page: starting here stops voice mode or dictation elsewhere.

import { ICON, iconButton, pressed, toast } from '../../lib/dom';
import { command } from '../../lib/keys';
import { type Hearing, hear } from '../../lib/speech';
import type { Session } from '../../types/session';
import type { VoiceState } from '../../types/voice';
import { renderCard } from '../card/render';
import { cur } from '../card/session';
import { endVoiceMode, voiceModeOf } from './voicemode';

let active: { S: Session; hearing?: Hearing; button: HTMLButtonElement } | undefined;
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

/** Stop dictating, wherever it is; what was said so far still arrives. */
export function stopDictation() {
  active?.hearing?.stop();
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
    onWords: (heard, interim) => type(`${heard} ${interim}`.trim()),
    onState: state => showVoice(S, state),
    onEnd: error => {
      if (error) toast(error);
      if (active === mine) active = undefined;
      pressed(button, false);
      showVoice(S);
      S.ta.focus();
    },
  });
  if (!hearing) {
    if (active === mine) active = undefined;
    pressed(button, false);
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
  when: () => !!active,
  key: () => stopDictation(),
});
