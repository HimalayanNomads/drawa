// Reading a card's reply aloud while it's written, the way a live voice model talks: each sentence is spoken as
// soon as it's complete, not after the whole reply. Voice mode starts a reading for each turn (beginReply); with
// Settings › Voice › Read replies aloud on "always", the focused card's replies are read after typed messages too.
// Text that streams while a reading is quiet (you talked over it, or pressed Esc) is passed over, not saved for later.
import { seenInOwnTab } from '../../canvas/core/onlywindow';
import { command } from '../../lib/keys';
import { only } from '../../lib/only';
import { prefs } from '../../lib/prefs';
import { lastSentenceEnd, speakable } from '../../lib/speakable';
import { hush, type Speaker, speaker, speaking } from '../../lib/speech';
import { type Session, SessionStopReason } from '../../types/session';
import { onConversationGone } from '../card/gone';
import { onStop } from '../card/notify';
import { cur } from '../card/session';
import { onReplyText } from '../stream/stream';
import { talksElsewhere } from './dictate';
import { voiceModeOf, voiceModeOn } from './voicemode';

const MAX_SPOKEN = 1500; // about a minute and a half: past that it's quicker to read the screen

interface Reading {
  said: Map<Element, number>; // how much of each text block's speakable text has been taken
  total: number;
  quiet: boolean;
  capped: boolean;
  voice?: Speaker;
  onStart?: () => void;
  after?: Promise<void>; // the reading before, still saying its last sentences: this one starts once it's done
  finishing?: Promise<void>;
}
const readings = new Map<Session, Reading>();

/** Start reading this card's reply as it streams; `onStart` runs when it first makes a sound. `after`: the reading
 *  before is finishing (its turn is over), so it's left to end and this one follows it. */
export function beginReply(S: Session, onStart?: () => void, after?: Promise<void>) {
  const prior = readings.get(S);
  if (!after) prior?.voice?.stop();
  // blocks a reading you talked over already started on are passed over: their rest stays on screen
  const said = new Map([...(prior?.said.keys() ?? [])].map(block => [block, Number.POSITIVE_INFINITY]));
  const reading: Reading = { said, total: 0, quiet: false, capped: false, onStart, after };
  readings.set(S, reading);
  return reading;
}

/** Stop reading this reply aloud; the rest of it streams on screen only. */
export function quietReply(S: Session) {
  const reading = readings.get(S);
  if (!reading) return;
  reading.quiet = true;
  reading.voice?.stop();
}

// a closed or cleared card's reply stops being read
onConversationGone(S => {
  quietReply(S);
  readings.delete(S);
});

/** Nothing more is coming for this reply: resolves once what was taken has been said (at once if nothing was). */
export function finishReply(S: Session): Promise<void> {
  const reading = readings.get(S);
  if (!reading) return Promise.resolve();
  reading.finishing ??= (reading.voice?.finish() ?? Promise.resolve()).then(() => {
    if (readings.get(S) === reading) readings.delete(S);
  });
  return reading.finishing;
}

/** Did this reply say anything aloud yet? */
export const spokeReply = (S: Session) => !!readings.get(S)?.voice;

/** Is it this tab that reads this card? One open in a browser tab of its own is read by the tab you're at, or by the one
 *  where voice mode is on for it, not by both. (The tab of one of its windows, a sub-agent's say, doesn't read it.) */
const readsHere = (S: Session) =>
  !talksElsewhere(S) && (only ? only === S.cid && document.hasFocus() : !seenInOwnTab(S.cid));
/** A reply read aloud without voice mode: the focused card's, when you've asked for that in Settings and the message it
 *  answers was sent from this device (lib/sent.ts). */
const readsTyped = (S: Session) =>
  prefs().readAloud === 'always' && !!S.askedHere && S === cur && !voiceModeOn() && readsHere(S);

const passed = new WeakMap<Element, number>(); // how much of a block came while it wasn't this tab's, or card's, to read

onReplyText((S, block, markdown, done, live) => {
  let reading = readings.get(S);
  if (!voiceModeOf(S) && prefs().readAloud === 'always') {
    if (reading && !reading.quiet && !reading.voice?.stopped && !reading.finishing && !readsHere(S)) {
      // you went to its other tab, which reads on from here
      for (const [element, upTo] of reading.said) passed.set(element, upTo);
      reading.voice?.stop();
      readings.delete(S);
      reading = undefined;
    }
    if (!reading || reading.finishing) {
      // a new turn (one sent while the last reply's end was still being said starts a reading that follows it)
      if (!readsTyped(S)) {
        const text = speakable(markdown, done);
        return void passed.set(block, done ? text.length : lastSentenceEnd(text, 0));
      }
      if (!reading) hush(); // another card's reply: one voice at a time
      reading = beginReply(S, undefined, reading?.finishing);
    }
  }
  // false: asked on another device (voice mode here may be waiting on the turn all the same)
  if (!reading || reading.finishing || S.askedHere === false) return;
  const text = speakable(markdown, done),
    from = reading.said.get(block) ?? passed.get(block) ?? 0,
    upTo = done ? text.length : lastSentenceEnd(text, from);
  if (upTo <= from) return;
  reading.said.set(block, upTo);
  // the backlog a reload or take-over reads was written before you were listening: pass it over, read what follows
  if (!live) return;
  if (reading.quiet || reading.capped || reading.voice?.stopped) return;
  let piece = text.slice(from, upTo);
  if (reading.total + piece.length > MAX_SPOKEN) {
    const room = piece.slice(0, Math.max(0, MAX_SPOKEN - reading.total)),
      cut = lastSentenceEnd(`${room} `, 0);
    piece = `${room.slice(0, cut)} The rest is on screen.`;
    reading.capped = true;
  }
  reading.total += piece.length;
  reading.voice ??= speaker(reading.onStart, reading.after);
  reading.voice.add(piece);
});

// a reading that voice mode didn't start ends with its turn (voice mode finishes its own, to listen after it)
onStop((S, reason) => {
  const over = reason === SessionStopReason.Done || reason === SessionStopReason.Failed;
  if (over && !voiceModeOf(S)) void finishReply(S);
});

command({
  label: 'Stop reading the reply aloud',
  group: 'Message box',
  keys: ['Escape'],
  anywhere: true,
  when: () => speaking() && !(cur && voiceModeOf(cur)),
  key: () => {
    hush();
    return false; // Esc still does what it does where you are (leaves the message box)
  },
});
