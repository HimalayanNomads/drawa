// Speech for the message box: hear() turns what you say into text and speak() reads text aloud. Each picks its
// engine from your settings (voiceInput, voiceOutput): local whisper.cpp and Piper when they're installed
// (internal/voice, `drawa --voices-install` or Settings › Voice), else the browser's own (speechweb.ts and
// speechSynthesis). The microphone works only on a secure page: localhost, or https.
import { type LocalVoices, VoiceEngine, type VoiceState } from '../types/voice';
import { api } from './api';
import { toast } from './dom';
import { prefs } from './prefs';
import { localHear } from './speechlocal';
import { webHear, webHears } from './speechweb';

export interface HearOptions {
  untilPause: boolean; // stop by itself when you pause (voice mode), else when stop() is called
  onWords(heard: string, interim: string): void; // everything settled so far, and the words still being guessed
  onState?(state: VoiceState): void;
  onEnd(error?: string): void; // error: why it stopped, worded for a toast
}
export interface Hearing {
  stop(): void; // finish: what was said so far still arrives
  abort(): void; // throw it away
}

let voices: Promise<LocalVoices> | undefined;
const NONE: LocalVoices = { speak: false, typing: false, canSpeak: false, installing: false };
/** What's installed locally, asked once (fresh: ask again, after an install). */
export function localVoices(fresh = false): Promise<LocalVoices> {
  if (fresh || !voices) voices = api<LocalVoices>('voice').catch(() => NONE);
  return voices;
}

/** The language you speak: the browser's. ponytail: a setting if someone dictates in another language. */
const language = () => navigator.language || 'en-US';

/** Start listening; null when it can't (said why). */
export async function hear(options: HearOptions): Promise<Hearing | null> {
  if (!isSecureContext) {
    toast(
      'Browsers allow the microphone only on localhost or https. Open Drawa at localhost, or serve it over https (tailscale serve does)',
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

/** One utterance with the browser's voice; resolves when it ends or is cancelled. `stopped`: was it called off while
 *  the voices were still loading? */
async function sayInBrowser(text: string, stopped: () => boolean) {
  if (!('speechSynthesis' in window)) return;
  const voice = await pickVoice();
  if (stopped()) return;
  await new Promise<void>(resolve => {
    const utterance = new SpeechSynthesisUtterance(text);
    if (voice) utterance.voice = voice;
    utterance.lang = voice?.lang ?? language();
    utterance.onend = utterance.onerror = () => resolve();
    speechSynthesis.speak(utterance);
  });
}

/** Piper's WAV for one piece of text, from the server; null when it couldn't (the browser reads it instead). */
async function synthesize(text: string): Promise<Blob | null> {
  const response = await fetch('/api/speak', {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ text }),
  }).catch(() => null);
  return response?.ok ? response.blob() : null;
}

/** Play a WAV; resolves when it ends or is stopped. */
function play(wav: Blob, onAudio: (audio: HTMLAudioElement) => void) {
  const url = URL.createObjectURL(wav),
    audio = new Audio(url);
  onAudio(audio);
  return new Promise<void>(resolve => {
    audio.onended = audio.onerror = audio.onpause = () => resolve();
    audio.play().catch(() => resolve());
  }).finally(() => URL.revokeObjectURL(url));
}

/** A voice that reads text as it arrives, the way a live voice model talks: add() a sentence or more as soon as
 *  it's written and it's spoken in turn; finish() says nothing more is coming and resolves once it's all been said;
 *  stop() goes quiet at once. With Piper, the next sentence is made while this one plays, so there's no gap. */
export interface Speaker {
  add(text: string): void;
  finish(): Promise<void>;
  stop(): void;
  stopped: boolean;
}

const SENTENCE = /[^.!?;:\n]+(?:[.!?;:]+|\n|$)\s*/g;
const speakers = new Set<Speaker>();

/** A new Speaker; `onStart` runs when it first makes a sound. */
export function speaker(onStart?: () => void): Speaker {
  const queue: string[] = [];
  let ended = false,
    running = false,
    started = false,
    audio: HTMLAudioElement | undefined,
    next: { text: string; wav: Promise<Blob | null> } | undefined, // Piper's audio for queue[0], made while the one before plays
    done: () => void = () => {};
  const finished = new Promise<void>(resolve => {
    done = resolve;
  });
  const local = (async () => prefs().voiceOutput !== VoiceEngine.Browser && (await localVoices()).speak)();
  const self: Speaker = {
    stopped: false,
    add(text) {
      if (self.stopped) return;
      // short pieces join the one before, so the voice isn't chopped into words
      for (const sentence of text.match(SENTENCE) ?? []) {
        const clean = sentence.trim();
        if (!clean) continue;
        const last = queue.length - 1;
        if (last >= 0 && queue[last].length + clean.length < 60) queue[last] += ` ${clean}`;
        else queue.push(clean);
      }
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
      audio?.pause();
      if ('speechSynthesis' in window) speechSynthesis.cancel();
      speakers.delete(self);
      done();
    },
  };
  speakers.add(self);
  const pump = async () => {
    if (running) return;
    running = true;
    const useLocal = await local;
    while (!self.stopped && queue.length) {
      const text = queue.shift()!,
        // the prefetch counts only if that piece wasn't added to since (add() joins short pieces onto the last)
        made = useLocal ? (next?.text === text ? next.wav : synthesize(text)) : null;
      next = useLocal && queue.length ? { text: queue[0], wav: synthesize(queue[0]) } : undefined;
      if (!started) {
        started = true;
        onStart?.();
      }
      const wav = made && (await made);
      if (self.stopped) break;
      if (wav) await play(wav, playing => (audio = playing));
      else await sayInBrowser(text, () => self.stopped);
    }
    running = false;
    if (self.stopped || (ended && !queue.length)) {
      speakers.delete(self);
      done();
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
