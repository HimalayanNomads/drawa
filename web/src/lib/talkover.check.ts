// Talking over a reply stops it; the reply's own echo doesn't. Run: cd web && pnpm dlx tsx src/lib/talkover.check.ts
import { TalkOver, talkDetector } from './talkover';

const RATE = 48000,
  BLOCK = 128; // what an AudioWorklet hands over at a time

/** Sound shaped like a voice: pulses 110 times a second that die away in between, in syllables of 180ms with 70ms
 *  gaps, now and then a pause. `loudness` is about its overall level (RMS). */
const voice = (at: number, loudness: number) =>
  at % 0.25 < 0.18 && at % 3 < 2.6
    ? loudness * 3.4 * Math.exp(-((at * 110) % 1) * 5) * Math.sin(2 * Math.PI * 700 * at) * (1 + 0.3 * Math.sin(at * 5))
    : 0;

interface Scene {
  seconds: number;
  echo?: number; // how loud the reply comes back, while it plays
  room?: number; // steady noise
  you?: { from: number; to: number; loudness: number };
}
/** Run a scene, the reply going quiet when it's held (its echo with it, 50ms later): when it stopped (-1: never), and
 *  how often it was held for nothing. */
function run({ seconds, echo = 0, room = 0.001, you }: Scene) {
  const talking = talkDetector(RATE),
    block = new Float32Array(BLOCK);
  let quietFrom = Number.POSITIVE_INFINITY,
    resumes = 0,
    seed = 1;
  for (let start = 0; start < seconds; start += BLOCK / RATE) {
    for (let index = 0; index < BLOCK; index++) {
      const at = start + index / RATE;
      seed = (seed * 16807) % 2147483647;
      block[index] =
        room * 3.4 * (seed / 1073741823.5 - 1) * 0.5 +
        (at < quietFrom + 0.05 ? voice(at + 0.1, echo) : 0) +
        (you && at >= you.from && at < you.to ? voice(at - you.from, you.loudness) : 0);
    }
    const now = talking(block);
    if (now === TalkOver.Hold) quietFrom = start;
    if (now === TalkOver.Stop) return { at: start, resumes };
    if (now === TalkOver.Resume) {
      quietFrom = Number.POSITIVE_INFINITY;
      resumes++;
    }
  }
  return { at: -1, resumes };
}
/** Throw unless it holds. */
const check = (holds: boolean, what: string, got: unknown) => {
  if (!holds) throw new Error(`${what} (got ${JSON.stringify(got)})`);
};

for (const loudness of [0.15, 0.07, 0.02, 0.013]) {
  const got = run({ seconds: 5, you: { from: 1.5, to: 5, loudness } });
  check(got.at > 1.5 && got.at < 2.3, `talking at ${loudness} stops it within a second`, got);
}
let got = run({ seconds: 6, echo: 0.006, you: { from: 3, to: 6, loudness: 0.02 } });
check(got.at > 3 && got.at < 4.2, 'a normal voice over a little echo is heard', got);
got = run({ seconds: 6, echo: 0.02, you: { from: 3, to: 6, loudness: 0.08 } });
check(got.at > 3 && got.at < 4.2, 'a louder one over more echo is heard', got);
got = run({ seconds: 6, room: 0.006, you: { from: 2, to: 6, loudness: 0.03 } });
check(got.at > 2 && got.at < 3.2, 'and one in a noisy room', got);
got = run({ seconds: 4, echo: 0.006, you: { from: 0.2, to: 4, loudness: 0.05 } });
check(got.at > 0 && got.at < 2.5, 'talking the moment the reply starts is heard', got);
got = run({ seconds: 6 });
check(got.at < 0 && !got.resumes, 'silence does nothing', got);
got = run({ seconds: 5, you: { from: 1.5, to: 1.68, loudness: 0.2 } });
check(got.at < 0, 'a cough or a knock stops nothing', got);
for (const echo of [0.005, 0.02, 0.05]) {
  got = run({ seconds: 60, echo });
  check(got.at < 0 && got.resumes <= 6, `the reply's own echo at ${echo} stops nothing, and rarely holds it`, got);
}

console.log('talkover: ok');
