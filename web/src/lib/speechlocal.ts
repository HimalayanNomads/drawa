// Voice typing with local whisper.cpp (internal/voice): the microphone is recorded here, cut when you pause (voice
// mode) or press stop, and the server turns the recording into text. Nothing leaves this computer, but there are no
// live words: the text arrives a second or two after you stop.
import { VoiceState } from '../types/voice';
import { toast } from './dom';
import type { Hearing, HearOptions } from './speech';

const RATE = 16000; // what whisper.cpp takes (internal/voice validWav)
const MAX_SECONDS = 115; // under the server's two minutes
const PAUSE_MS = 1000; // quiet this long after speech ends what you're saying, in voice mode
const LEAD_SECONDS = 0.4; // kept before the first loud sound, so a soft first word isn't cut

// A tiny AudioWorklet that hands each block of samples to the page. A Blob URL keeps it in this file.
const WORKLET = `registerProcessor('drawa-recorder', class extends AudioWorkletProcessor {
  process(inputs) { const channel = inputs[0] && inputs[0][0]; if (channel) this.port.postMessage(channel.slice(0)); return true; }
});`;
let workletUrl: string | undefined;

/** Average the samples down to 16kHz (the mic runs at 44.1 or 48kHz). */
function downsample(samples: Float32Array, from: number): Float32Array {
  const ratio = from / RATE,
    out = new Float32Array(Math.floor(samples.length / ratio));
  for (let index = 0; index < out.length; index++) {
    const start = Math.floor(index * ratio),
      end = Math.min(samples.length, Math.floor((index + 1) * ratio));
    let sum = 0;
    for (let at = start; at < end; at++) sum += samples[at];
    out[index] = end > start ? sum / (end - start) : 0;
  }
  return out;
}

/** 16-bit mono PCM in a WAV header, as base64 for the JSON body. */
function wavBase64(samples: Float32Array): string {
  const bytes = new Uint8Array(44 + samples.length * 2),
    view = new DataView(bytes.buffer);
  const text = (at: number, value: string) =>
    [...value].forEach((char, index) => view.setUint8(at + index, char.charCodeAt(0)));
  text(0, 'RIFF');
  view.setUint32(4, 36 + samples.length * 2, true);
  text(8, 'WAVEfmt ');
  view.setUint32(16, 16, true);
  view.setUint16(20, 1, true); // PCM
  view.setUint16(22, 1, true); // mono
  view.setUint32(24, RATE, true);
  view.setUint32(28, RATE * 2, true);
  view.setUint16(32, 2, true);
  view.setUint16(34, 16, true);
  text(36, 'data');
  view.setUint32(40, samples.length * 2, true);
  samples.forEach((sample, index) => view.setInt16(44 + index * 2, Math.max(-1, Math.min(1, sample)) * 0x7fff, true));
  let binary = '';
  for (let at = 0; at < bytes.length; at += 0x8000) binary += String.fromCharCode(...bytes.subarray(at, at + 0x8000));
  return btoa(binary);
}

/** The words in a recording, from the server. */
async function transcribe(samples: Float32Array): Promise<string> {
  const response = await fetch('/api/transcribe', {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ wav: wavBase64(samples) }),
  });
  const answer = await response.json().catch(() => ({}));
  if (!response.ok) throw new Error(answer.error || response.statusText);
  return answer.text ?? '';
}

/** Start recording for whisper.cpp; null when the microphone can't be used (said why). */
export async function localHear(options: HearOptions): Promise<Hearing | null> {
  let stream: MediaStream;
  try {
    stream = await navigator.mediaDevices.getUserMedia({
      audio: { channelCount: 1, echoCancellation: true, noiseSuppression: true },
    });
  } catch (e) {
    const name = (e as DOMException).name;
    toast(
      name === 'NotAllowedError'
        ? "Drawa can't use the microphone: allow it in the browser's site settings"
        : name === 'NotFoundError'
          ? 'No microphone was found'
          : `Couldn't open the microphone: ${(e as Error).message}`,
    );
    return null;
  }
  const audio = new AudioContext();
  workletUrl ??= URL.createObjectURL(new Blob([WORKLET], { type: 'text/javascript' }));
  try {
    await audio.audioWorklet.addModule(workletUrl);
  } catch (e) {
    stream.getTracks().forEach(track => track.stop());
    audio.close();
    toast(`Couldn't record: ${(e as Error).message}`);
    return null;
  }
  const source = audio.createMediaStreamSource(stream),
    recorder = new AudioWorkletNode(audio, 'drawa-recorder');
  source.connect(recorder);
  recorder.connect(audio.destination); // a node nothing pulls from isn't run; it outputs silence
  const blocks: Float32Array[] = [];
  let length = 0,
    floor = 0.01, // the room's noise level, learned as it goes
    voiceAt = -1, // the block where speech was first heard
    lastLoud = 0,
    done = false;
  const maxSamples = MAX_SECONDS * audio.sampleRate;

  /** Stop recording; `keep` sends what was said to be transcribed, otherwise it's thrown away. */
  const finish = async (keep: boolean) => {
    if (done) return;
    done = true;
    recorder.port.onmessage = null;
    source.disconnect();
    recorder.disconnect();
    stream.getTracks().forEach(track => track.stop());
    audio.close();
    if (!keep || voiceAt < 0) return options.onEnd();
    // from a little before the first loud block to the end
    let skip = 0;
    for (let index = 0, lead = voiceAt - Math.ceil((LEAD_SECONDS * audio.sampleRate) / 128); index < lead; index++)
      skip += blocks[index]?.length ?? 0;
    const all = new Float32Array(length - skip);
    let at = 0,
      seen = 0;
    for (const block of blocks) {
      if (seen + block.length > skip) {
        const from = Math.max(0, skip - seen);
        all.set(block.subarray(from), at);
        at += block.length - from;
      }
      seen += block.length;
    }
    options.onState?.(VoiceState.Transcribing);
    try {
      options.onWords(await transcribe(downsample(all, audio.sampleRate)), '');
      options.onEnd();
    } catch (e) {
      options.onEnd(`Couldn't turn the recording into text: ${(e as Error).message}`);
    }
  };

  recorder.port.onmessage = ({ data }: MessageEvent<Float32Array>) => {
    blocks.push(data);
    length += data.length;
    let energy = 0;
    for (const sample of data) energy += sample * sample;
    const level = Math.sqrt(energy / data.length),
      now = performance.now();
    if (level > Math.max(0.015, floor * 3)) {
      if (voiceAt < 0) voiceAt = blocks.length - 1;
      lastLoud = now;
    } else floor = floor * 0.95 + level * 0.05; // quiet blocks teach the noise level
    if (length >= maxSamples) void finish(true);
    else if (options.untilPause && voiceAt >= 0 && now - lastLoud > PAUSE_MS) void finish(true);
  };
  options.onState?.(VoiceState.Listening);
  return { stop: () => void finish(true), abort: () => void finish(false) };
}

const BARGE_MS = 350; // this long of talking over a reply stops it

/** Listen for you starting to talk while a reply is read aloud, and call `onVoice` once when you do; returns what
 *  stops listening, or null when the microphone can't be used. The browser's echo cancellation takes out most of the
 *  reply, and the level that counts as talking keeps rising with what's left of it, so its own voice doesn't stop it.
 *  ponytail: on speakers in a loud room it can still miss you or hear itself; headphones are the sure way, and
 *  Settings › Voice turns it off. */
export async function watchForVoice(onVoice: () => void): Promise<(() => void) | null> {
  let stream: MediaStream;
  try {
    stream = await navigator.mediaDevices.getUserMedia({
      audio: { channelCount: 1, echoCancellation: true, noiseSuppression: true, autoGainControl: false },
    });
  } catch {
    return null;
  }
  const audio = new AudioContext();
  workletUrl ??= URL.createObjectURL(new Blob([WORKLET], { type: 'text/javascript' }));
  try {
    await audio.audioWorklet.addModule(workletUrl);
  } catch {
    stream.getTracks().forEach(track => track.stop());
    audio.close();
    return null;
  }
  const source = audio.createMediaStreamSource(stream),
    recorder = new AudioWorkletNode(audio, 'drawa-recorder');
  source.connect(recorder);
  recorder.connect(audio.destination);
  let floor = 0.02,
    loudSince = 0,
    stopped = false;
  const armed = performance.now() + 700; // first it learns how loud the reply's echo is
  const stop = () => {
    if (stopped) return;
    stopped = true;
    recorder.port.onmessage = null;
    source.disconnect();
    recorder.disconnect();
    stream.getTracks().forEach(track => track.stop());
    audio.close();
  };
  recorder.port.onmessage = ({ data }: MessageEvent<Float32Array>) => {
    let energy = 0;
    for (const sample of data) energy += sample * sample;
    const level = Math.sqrt(energy / data.length),
      now = performance.now();
    if (now < armed) {
      floor = Math.max(floor * 0.9 + level * 0.1, 0.01);
      return;
    }
    if (level > Math.max(0.04, floor * 3)) {
      loudSince ||= now;
      if (now - loudSince >= BARGE_MS) {
        stop();
        onVoice();
      }
      floor = floor * 0.998 + level * 0.002; // what's left of the reply's echo slowly raises the bar
    } else {
      loudSince = 0;
      floor = floor * 0.98 + level * 0.02;
    }
  };
  return stop;
}
