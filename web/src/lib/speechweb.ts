// Voice typing with the browser's own Web Speech API: live words as you talk. Chrome and Edge can run it on this
// computer (`processLocally`, after a one-time language pack download); otherwise the browser sends the audio to its
// maker's service, which we use only after you've said yes once. Firefox has none: lib/speech.ts says so.

import { VoiceState } from '../types/voice';
import { confirmBox, toast } from './dom';
import type { Hearing, HearOptions } from './speech';

// The Web Speech recognition API isn't in TypeScript's DOM types: just the part we use.
interface RecognitionResult {
  isFinal: boolean;
  0: { transcript: string };
}
interface RecognitionEvent {
  results: ArrayLike<RecognitionResult>;
}
interface Recognition {
  lang: string;
  continuous: boolean;
  interimResults: boolean;
  processLocally?: boolean;
  start(): void;
  stop(): void;
  abort(): void;
  onresult: ((event: RecognitionEvent) => void) | null;
  onerror: ((event: { error: string }) => void) | null;
  onend: (() => void) | null;
}
interface PackOptions {
  langs: string[];
  processLocally: boolean;
}
interface RecognitionClass {
  new (): Recognition;
  available?: (options: PackOptions) => Promise<string>;
  install?: (options: PackOptions) => Promise<boolean>;
}
const browserWindow = window as unknown as {
  SpeechRecognition?: RecognitionClass;
  webkitSpeechRecognition?: RecognitionClass;
};
const Recognizer = browserWindow.SpeechRecognition ?? browserWindow.webkitSpeechRecognition;

/** Can this browser turn speech into text at all? */
export const webHears = () => !!Recognizer;

/** How long a pause ends what you're saying, in voice mode. */
const PAUSE_MS = 1100;
const CLOUD_KEY = 'drawa:voice:cloud',
  PACK_DECLINED_KEY = 'drawa:voice:no-pack:';

/** Can speech be turned into text on this computer: true, false (use the browser's service), or null when the
 *  language pack failed to download (said why). Asks once before downloading the pack. */
async function onDevice(lang: string): Promise<boolean | null> {
  if (!Recognizer?.available || !Recognizer.install) return false;
  const pack = { langs: [lang], processLocally: true };
  let status: string;
  try {
    status = await Recognizer.available(pack);
  } catch {
    return false;
  }
  if (status === 'available') return true;
  if (status === 'unavailable' || localStorage.getItem(PACK_DECLINED_KEY + lang)) return false;
  const download = await confirmBox(
    `Download speech for ${lang}?`,
    'Your browser can turn speech into text on this computer after a one-time download of its language pack. What you say then never leaves this computer.',
    'Download',
  );
  if (!download) {
    localStorage.setItem(PACK_DECLINED_KEY + lang, '1');
    return false;
  }
  toast('Downloading the speech pack…');
  if (await Recognizer.install(pack).catch(() => false)) return true;
  toast("The speech pack didn't download. Try again later");
  return null;
}

/** Has the user agreed to the browser sending audio to its maker? Asks the first time. */
async function cloudAllowed() {
  if (localStorage.getItem(CLOUD_KEY) === 'yes') return true;
  const allowed = await confirmBox(
    "Use your browser's speech service?",
    "This browser can't turn speech into text on this computer, so it sends what you say to its maker (Google for Chrome, Microsoft for Edge, Apple for Safari). Local voice typing in Settings › Voice keeps it on this computer.",
    'Use it',
  );
  if (allowed) localStorage.setItem(CLOUD_KEY, 'yes');
  return allowed;
}

/** What a recognition error means for you, or '' for one that just ends listening. */
function why(error: string, local: boolean) {
  if (error === 'not-allowed') return "Drawa can't use the microphone: allow it in the browser's site settings";
  if (error === 'audio-capture') return 'No microphone was found';
  if (error === 'network') return "The browser couldn't reach its speech service";
  if (error === 'service-not-allowed')
    return local ? "This browser's speech pack isn't ready yet" : "This browser's speech service isn't available";
  if (error === 'language-not-supported') return "The browser can't recognise this language";
  return ''; // no-speech, aborted: nothing to say
}

/** Start listening with the browser's recognizer; null when it can't (said why) or you declined. */
export async function webHear(options: HearOptions, lang: string): Promise<Hearing | null> {
  if (!Recognizer) return null;
  const local = await onDevice(lang);
  if (local === null || (!local && !(await cloudAllowed()))) return null;
  const recognition = new Recognizer();
  recognition.lang = lang;
  recognition.continuous = true;
  recognition.interimResults = true;
  if (local) recognition.processLocally = true;
  let pause = 0,
    error = '';
  recognition.onresult = event => {
    // read from the start each time: a recognizer may deliver a settled result again, which adding on would double
    let heard = '',
      interim = '';
    for (const result of Array.from(event.results)) {
      if (result.isFinal) heard = `${heard} ${result[0].transcript}`.replace(/\s+/g, ' ').trim();
      else interim += result[0].transcript;
    }
    options.onWords(heard, interim.trim());
    if (!options.untilPause) return;
    clearTimeout(pause);
    pause = window.setTimeout(() => recognition.stop(), PAUSE_MS);
  };
  recognition.onerror = event => {
    error = why(event.error, local);
  };
  recognition.onend = () => {
    clearTimeout(pause);
    options.onEnd(error || undefined);
  };
  try {
    recognition.start();
  } catch (e) {
    toast(`Couldn't start listening: ${(e as Error).message}`);
    return null;
  }
  options.onState?.(VoiceState.Listening);
  return { stop: () => recognition.stop(), abort: () => recognition.abort() };
}
