// Telling that you've started talking while a reply is read aloud (watchForVoice in speechlocal.ts). It works in two
// steps, because the reply leaks from the speakers into the microphone and a normal voice is no louder than that
// leak: at the first hint of a voice the reply is held, which takes the leak away, and only what's still there in the
// silence counts as you. A wrong guess costs a short pause. No imports: talkover.check.ts runs it without a browser.

/** What to do now: hold the reply (that may be you), stop it (it is), or carry on with it (it wasn't). */
export enum TalkOver {
  Hold,
  Stop,
  Resume,
}

const WINDOW = 0.03, // seconds judged at a time: a voice dips between its pulses every few ms, so no shorter stretch of it stays loud
  LEARN = 0.3, // seconds spent first on how loud the reply's echo is,
  LEARNT = 0.012, // and the loudest it can come out as: you may be talking already, and that mustn't set a bar you don't reach
  HINT = 0.12, // this many seconds of something louder than the echo hold the reply
  SETTLE = 0.15, // then the last of the echo dies away
  SURE = 0.12, // and this many seconds of sound after that are you
  HOLD = 0.7, // or, this long after holding it, it wasn't
  QUIETEST = 0.008, // the least that can be a voice (RMS, full scale is 1): a normal one, on a laptop's microphone, is about 0.02
  OVER = 2.5, // it's this many times louder than what's there without it (the echo, the room)
  WARIER = 1.6, // after a wrong guess it takes this many times more to hold the reply again,
  WARIEST = 6, // up to this many
  TRUST = 0.04; // and that wears off by this much a second
// ponytail: tuned on recorded voices and simulated echo, not on real speakers in a real room; these are the knobs

/** Give it the microphone's sound block by block; it answers when there's something to do about the reply. */
export function talkDetector(rate: number) {
  let energy = 0,
    count = 0,
    heard = 0,
    echo = QUIETEST / OVER, // how loud the reply comes back, on average
    room = QUIETEST, // how loud it is when nobody speaks: the quietest it's been
    wary = 1,
    talked = 0,
    held = -1; // seconds since the reply was held; below 0: it's playing
  return (block: Float32Array): TalkOver | undefined => {
    for (const sample of block) energy += sample * sample;
    count += block.length;
    const span = count / rate;
    if (span < WINDOW) return;
    const level = Math.sqrt(energy / count);
    energy = count = 0;
    room = Math.min(level, room * 1.01);

    if (held >= 0) {
      held += span;
      if (held > SETTLE && level > Math.max(QUIETEST, room * OVER)) talked += span;
      if (talked >= SURE) return TalkOver.Stop;
      if (held < HOLD) return;
      held = -1;
      talked = heard = 0; // the reply's sound comes back: learn its echo again, from where the bar was
      wary = Math.min(WARIEST, wary * WARIER);
      return TalkOver.Resume;
    }

    heard += span;
    wary = Math.max(1, wary - TRUST * span);
    const loud = heard > LEARN && level > Math.max(QUIETEST, echo * OVER) * wary;
    // a short gap between syllables takes only a little off; a knock is over before it adds up
    talked = loud ? talked + span : Math.max(0, talked - span / 4);
    // the bar goes up at once while it learns; later slowly, or the start of what you say would raise it over the rest
    echo += (level - echo) * (loud ? 0.008 : level < echo ? 0.01 : heard <= LEARN ? 0.3 : 0.05);
    if (heard <= LEARN) echo = Math.min(echo, LEARNT);
    if (talked < HINT) return;
    talked = held = 0;
    return TalkOver.Hold;
  };
}
