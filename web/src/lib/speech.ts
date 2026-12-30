// Speech for the message box: hear() turns what you say into text and speak() reads text aloud. Each picks its
// engine from your settings (voiceInput, voiceOutput): local whisper.cpp and Piper or Kokoro when they're installed
// (internal/voice, `drawa --voices-install` or Settings › Voice), else the browser's own (speechweb.ts and
// speechSynthesis). The microphone works only on a secure page: localhost, or https.
import { type LocalVoices, VoiceEngine, type VoiceState } from '../types/voice';
import { api } from './api';
import { toast } from './dom';
import { prefs } from './prefs';
import { sentences } from './speakable';
import { localHear, type Overheard } from './speechlocal';
import { webHear, webHears } from './speechweb';

export interface HearOptions {
  from?: Overheard; // you talked over a reply: carry on from what was already heard
  untilPause: boolean; // stop by itself when you pause (voice mode), else when stop() is called
  onWords(heard: string, interim: string): void; // everything settled so far, and the words still being guessed
  onState?(state: VoiceState): void;
  wanted?(): boolean; // asked after a long wait (a download): false when you called it off meanwhile
  onEnd(error?: string): void; // error: why it stopped, worded for a toast
}
export interface Hearing {
  stop(): void; // finish: what was said so far still arrives
  abort(): void; // throw it away
}

let voices: Promise<LocalVoices> | undefined;
const NONE: LocalVoices = { speak: false, typing: false, installing: false };
/** What's installed locally, asked once (fresh: ask again, after an install). */
export function localVoices(fresh = false): Promise<LocalVoices> {
  if (fresh || !voices) voices = api<LocalVoices>('voice').catch(() => NONE);
  return voices;
}

/** The language you speak: the browser's. ponytail: a setting if someone dictates in another language. */
const language = () => navigator.language || 'en-US';

/** Start listening; null when it can't (said why). */
export async function hear(options: HearOptions): Promise<Hearing | null> {
  const hearing = await listenWith(options);
  if (!hearing) options.from?.mic.close();
  return hearing;
}
/** hear(), with the engine your settings pick. */
async function listenWith(options: HearOptions): Promise<Hearing | null> {
  if (!isSecureContext) {
    toast(
      'Browsers allow the microphone only on localhost or https. Open Drawa at localhost, or start it with --tailscale for an https link',
    );
    return null;
  }
  const engine = prefs().voiceInput,
    local = (await localVoices()).typing;
  if (engine === VoiceEngine.Local || (engine === VoiceEngine.Auto && local)) {
    if (local) return localHear(options);
    toast("Local voice typing isn't installed: install it in Settings › Voice");
    return null;
  }
  options.from?.mic.close(); // the browser's recognizer opens its own: what was already said is lost to it
  if (webHears()) return webHear(options, language());
  toast(
    "This browser can't do voice typing. Install local voice typing in Settings › Voice, or use Chrome, Edge or Safari",
  );
  return null;
}

/* ---------- speaking ---------- */

const VOICE_KEY = 'drawa:voice:name'; // the browser voice you picked, kept in this browser

/** The browser's voices, once it has loaded them (Chrome loads them after the page). */
export function browserVoices(): Promise<SpeechSynthesisVoice[]> {
  if (!('speechSynthesis' in window)) return Promise.resolve([]);
  const now = speechSynthesis.getVoices();
  if (now.length) return Promise.resolve(now);
  return new Promise(resolve => {
    const done = () => resolve(speechSynthesis.getVoices());
    speechSynthesis.addEventListener('voiceschanged', done, { once: true });
    setTimeout(done, 1500); // some browsers never fire it
  });
}
export const browserVoice = () => localStorage.getItem(VOICE_KEY) ?? '';
export const setBrowserVoice = (name: string) =>
  name ? localStorage.setItem(VOICE_KEY, name) : localStorage.removeItem(VOICE_KEY);

/** The voice to use: the one you picked, else one on this computer in your language, else the browser's default. */
async function pickVoice() {
  const all = await browserVoices(),
    lang = language().toLowerCase(),
    base = lang.split('-')[0];
  return (
    all.find(voice => voice.name === browserVoice()) ??
    all.find(voice => voice.localService && voice.lang.toLowerCase() === lang) ??
    all.find(voice => voice.localService && voice.lang.toLowerCase().startsWith(base)) ??
    all.find(voice => voice.lang.toLowerCase().startsWith(base))
  );
}

let saying: { text: string; level: () => number } | undefined;
/** What's being read aloud right now, and how loud it is at this moment (RMS, 0 to 1), for the voice deck. */
export const nowSaying = () => saying;

const HUM = 0.03, // the browser's voices give no sound to measure: a low line while one speaks,
  WORD = 0.12, // and a bump at each word it says it has reached
  WORD_MS = 220;

/** One utterance with the browser's voice; resolves when it ends or is cancelled. `stopped`: was it called off while
 *  the voices were still loading? */
async function sayInBrowser(text: string, stopped: () => boolean) {
  if (!('speechSynthesis' in window)) return;
  const voice = await pickVoice();
  if (stopped()) return;
  let word = -WORD_MS;
  saying = { text, level: () => HUM + WORD * Math.max(0, 1 - (performance.now() - word) / WORD_MS) };
  const utterance = new SpeechSynthesisUtterance(text);
  uttering.add(utterance); // Chrome can drop onend for an utterance nothing else refers to (it's garbage collected)
  await new Promise<void>(resolve => {
    utterance.onboundary = () => {
      word = performance.now();
      spent = 0; // a word was said: it isn't stuck
    };
    if (voice) utterance.voice = voice;
    utterance.lang = voice?.lang ?? language();
    // in case onend never comes anyway, the sentence is over once the browser has been silent a while, or (Chrome's
    // online voices can stop partway through a long sentence while still saying they're speaking) once it has said
    // no word for a long time
    let quiet = 0,
      spent = 0; // since the last word, not counting holds
    // ponytail: voices that send no word events get a guessed slowest reading of the whole sentence (250ms a
    // character, slow enough for Chinese or Japanese, plus the time an online voice may take to start)
    const most = SILENT_CHECKS * 500 + 5000 + text.length * 250;
    const watch = setInterval(() => {
      quiet = speechSynthesis.speaking || speechSynthesis.pending || hold ? 0 : quiet + 1;
      if (!hold) spent += 500;
      if (quiet >= SILENT_CHECKS || spent > most || stopped()) {
        if (spent > most) speechSynthesis.cancel(); // stuck: nothing else would ever play
        end();
      }
    }, 500);
    const end = () => {
      clearInterval(watch);
      resolve();
    };
    utterance.onend = utterance.onerror = end;
    speechSynthesis.speak(utterance);
  });
  uttering.delete(utterance);
}
const uttering = new Set<SpeechSynthesisUtterance>();
const SILENT_CHECKS = 10; // 5s of the browser saying nothing: slow to start a sentence with an online voice, it isn't cut off

/** Does an installed voice read replies, rather than the browser's? */
export const speaksLocally = async () => prefs().voiceOutput !== VoiceEngine.Browser && (await localVoices()).speak;

/** The server's WAV for one piece of text; null when it couldn't (the browser reads it instead). */
async function synthesize(text: string): Promise<ArrayBuffer | null> {
  const response = await fetch('/api/speak', {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ text, voice: prefs().voiceName }),
  }).catch(() => null);
  return response?.ok ? response.arrayBuffer().catch(() => null) : null;
}

/** Play a WAV of `text`; resolves when it ends or is stopped (held isn't: it carries on). */
function play(text: string, wav: ArrayBuffer, onAudio: (silence: () => void) => void) {
  const url = URL.createObjectURL(new Blob([wav], { type: 'audio/wav' })),
    audio = new Audio(url);
  playing.add(audio);
  const data = new DataView(wav),
    rate = data.getUint32(24, true); // 16-bit mono after a 44-byte header, as both our engines write
  saying = {
    text,
    level: () => {
      if (audio.paused) return 0;
      const from = 44 + Math.floor(audio.currentTime * rate) * 2,
        to = Math.min(data.byteLength - 1, from + rate * 0.12); // 60ms of 2-byte samples
      let energy = 0;
      for (let at = from; at < to; at += 2) energy += (data.getInt16(at, true) / 0x8000) ** 2;
      return to > from ? Math.sqrt((energy * 2) / (to - from)) : 0;
    },
  };
  return new Promise<void>(resolve => {
    audio.onended = audio.onerror = () => resolve();
    audio.onpause = () => {
      if (!hold) resolve();
    };
    onAudio(() => {
      playing.delete(audio);
      resolve(); // first: held, it's paused already, and nothing else would say it's over
      audio.pause();
    });
    audio.play().catch(() => {
      if (!hold) resolve(); // (held before it got to start: it starts when that's over)
    });
  }).finally(() => {
    playing.delete(audio);
    URL.revokeObjectURL(url);
  });
}

/** A voice that reads text as it arrives, the way a live voice model talks: add() a sentence or more as soon as
 *  it's written and it's spoken in turn; finish() says nothing more is coming and resolves once it's all been said;
 *  stop() goes quiet at once. With a local voice, the next sentence is made while this one plays, so there's no gap. */
export interface Speaker {
  add(text: string): void;
  finish(): Promise<void>;
  stop(): void;
  stopped: boolean;
}

const speakers = new Set<Speaker>();

let hold: { over: Promise<void>; end: () => void } | undefined;
const playing = new Set<HTMLAudioElement>();
/** Hold what's being read aloud, mid-word, or carry on from there. */
export function holdSpeech(on: boolean) {
  if (on === !!hold) return;
  if ('speechSynthesis' in window) speechSynthesis[on ? 'pause' : 'resume']();
  if (on) {
    let end = () => {};
    const over = new Promise<void>(resolve => {
      end = resolve;
    });
    hold = { over, end };
    for (const audio of playing) audio.pause();
    return;
  }
  hold?.end();
  hold = undefined;
  for (const audio of playing) audio.play().catch(() => {});
}

/** A new Speaker; `onStart` runs when it first makes a sound. */
export function speaker(onStart?: () => void, after?: Promise<void>): Speaker {
  const queue: string[] = [];
  let ended = false,
    running = false,
    started = false,
    silence: (() => void) | undefined, // stops the sentence that's playing
    useLocal = false,
    next: Promise<ArrayBuffer | null> | undefined, // the audio for queue[0], made while the one before plays
    done: () => void = () => {};
  const finished = new Promise<void>(resolve => {
    done = resolve;
  });
  const local = speaksLocally();
  const prepare = () => {
    if (useLocal && queue.length) next ??= synthesize(queue[0]);
  };
  const self: Speaker = {
    stopped: false,
    add(text) {
      if (self.stopped) return;
      // short pieces join the one before, so the voice isn't chopped into words (unless its audio is being made)
      for (const clean of sentences(text)) {
        const last = queue.length - 1;
        if (last >= (next ? 1 : 0) && queue[last].length + clean.length < 60) queue[last] += ` ${clean}`;
        else queue.push(clean);
      }
      prepare(); // a sentence written while another plays
      void pump();
    },
    finish() {
      ended = true;
      void pump();
      return finished;
    },
    stop() {
      self.stopped = true;
      queue.length = 0;
      silence?.();
      if ('speechSynthesis' in window) speechSynthesis.cancel();
      holdSpeech(false);
      speakers.delete(self);
      done();
    },
  };
  speakers.add(self);
  const pump = async () => {
    if (running) return;
    running = true;
    try {
      useLocal = await local;
      await after; // the reading before this one says its last sentences first
      await say();
    } catch {
      // a sentence failed oddly: end the reading (the reply is on screen), or it would never end and voice mode
      // would never listen again; stopped, so the rest of the reply isn't read by a speaker nothing can hush
      self.stop();
    } finally {
      running = false;
      saying = undefined;
      if (self.stopped || (ended && !queue.length)) {
        speakers.delete(self);
        done();
      }
    }
  };
  const say = async () => {
    while (!self.stopped && queue.length) {
      const text = queue.shift()!,
        made = useLocal ? (next ?? synthesize(text)) : null;
      next = undefined;
      prepare();
      if (!started) {
        started = true;
        onStart?.();
      }
      const wav = made && (await made);
      if (self.stopped) break;
      while (hold && !self.stopped) await hold.over; // held between two sentences
      if (self.stopped) break;
      if (wav) await play(text, wav, stop => (silence = stop));
      else await sayInBrowser(text, () => self.stopped);
      saying = undefined;
    }
  };
  return self;
}

/** Read text aloud, resolving when it's done or hush() stops it. */
export function speak(text: string): Promise<void> {
  hush();
  const voice = speaker();
  voice.add(text);
  return voice.finish();
}

/** Is anything being read aloud? */
export const speaking = () => speakers.size > 0;

/** Stop everything being read aloud. */
export function hush() {
  for (const voice of [...speakers]) voice.stop();
  if ('speechSynthesis' in window) speechSynthesis.cancel();
  holdSpeech(false); // with nothing left to stop too, or what's read next would wait for ever
}

/* ---------- what to read aloud ---------- */

const SPOKEN_MAX = 700; // about 45 seconds: past that it's quicker to read the screen

/** Rendered Markdown as something worth hearing: code, tables and pictures named rather than read out, and a long
 *  reply cut at a sentence with a note that the rest is on screen. */
export function readable(blocks: Element[]): string {
  const text = blocks
    .map(block => {
      const copy = block.cloneNode(true) as Element;
      copy.querySelectorAll('pre').forEach(pre => pre.replaceWith(' The code is on screen. '));
      copy.querySelectorAll('table').forEach(table => table.replaceWith(' There is a table on screen. '));
      copy.querySelectorAll('img, svg, .mermaid, button').forEach(node => node.remove());
      copy.querySelectorAll('li, p, h1, h2, h3, h4').forEach(node => node.append('. '));
      return copy.textContent ?? '';
    })
    .join(' ')
    .replace(/\s+/g, ' ')
    .replace(/([.!?:;])\s*\.(\s|$)/g, '$1$2') // the periods added after items that already ended
    .trim();
  if (text.length <= SPOKEN_MAX) return text;
  const cut = text.slice(0, SPOKEN_MAX),
    end = Math.max(cut.lastIndexOf('. '), cut.lastIndexOf('? '), cut.lastIndexOf('! '));
  return `${end > 200 ? cut.slice(0, end + 1) : cut} The rest is on screen.`;
}
