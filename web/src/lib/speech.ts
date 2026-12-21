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
let playing: HTMLAudioElement | undefined,
  stopSpeaking: (() => void) | undefined,
  turn = 0; // bumped by every speak() and hush(): a reply still loading when you hushed it stays quiet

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

/** Read text aloud with the browser. Sentences go one at a time: Chrome cuts off one long utterance after ~15s. */
async function sayInBrowser(text: string, mine: number) {
  if (!('speechSynthesis' in window)) return;
  const voice = await pickVoice(),
    sentences = text.match(/[^.!?]+[.!?]*\s*/g) ?? [text];
  if (mine !== turn) return;
  speechSynthesis.cancel();
  await new Promise<void>(resolve => {
    stopSpeaking = resolve;
    sentences.forEach((sentence, index) => {
      const utterance = new SpeechSynthesisUtterance(sentence.trim());
      if (voice) utterance.voice = voice;
      utterance.lang = voice?.lang ?? language();
      if (index === sentences.length - 1) {
        utterance.onend = () => resolve();
        utterance.onerror = () => resolve();
      }
      speechSynthesis.speak(utterance);
    });
  });
}

/** Read text aloud with Piper on the server; false when it couldn't (the browser reads it instead). */
async function sayLocally(text: string, mine: number): Promise<boolean> {
  const response = await fetch('/api/speak', {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ text }),
  }).catch(() => null);
  if (!response?.ok) return false;
  const blob = await response.blob();
  if (mine !== turn) return true;
  const url = URL.createObjectURL(blob);
  playing = new Audio(url);
  const audio = playing;
  await new Promise<void>(resolve => {
    stopSpeaking = resolve;
    audio.onended = audio.onerror = () => resolve();
    audio.play().catch(() => resolve());
  });
  URL.revokeObjectURL(url);
  return true;
}

/** Read text aloud, resolving when it's done or hush() stops it. */
export async function speak(text: string): Promise<void> {
  hush();
  const mine = turn;
  if (!text.trim()) return;
  const engine = prefs().voiceOutput;
  if (engine !== VoiceEngine.Browser && (await localVoices()).speak && (await sayLocally(text, mine))) return;
  if (mine === turn) await sayInBrowser(text, mine);
}

/** Stop reading aloud. */
export function hush() {
  turn++;
  playing?.pause();
  playing = undefined;
  if ('speechSynthesis' in window) speechSynthesis.cancel();
  stopSpeaking?.();
  stopSpeaking = undefined;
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
