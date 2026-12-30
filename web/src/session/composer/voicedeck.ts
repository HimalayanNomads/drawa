// The voice deck: voice mode's own panel, fixed to the screen, so it stays with you wherever the canvas goes. A tape
// runs along its top: the agent's voice above the line, yours below it, a colored mark for each tool it uses and a
// tick every second. Under it, what's happening, the words being said, and what you can do about it.
// voicemode.ts opens it, tells it each change of state and closes it; the tape reads both voices by itself.
import { who } from '../../lib/agents';
import { button, ICON, make, reducedMotion } from '../../lib/dom';
import { openSettings } from '../../lib/settings';
import { localVoices, nowSaying, speaksLocally } from '../../lib/speech';
import { micLevel } from '../../lib/speechlocal';
import { onTheme } from '../../lib/theme';
import type { Session } from '../../types/session';
import { VoiceState } from '../../types/voice';
import { focus } from '../card/session';
import { onToolCall } from '../stream/stream';

/** What the deck's buttons do (voicemode.ts). */
interface DeckActions {
  skip(): void;
  end(): void;
}

const el = make('section', 'float');
el.id = 'voicedeck';
el.setAttribute('aria-label', 'Voice mode');
el.hidden = true;
const tape = make('canvas', 'tape'),
  them = make('span', 'track them'),
  you = make('span', 'track you', 'You'),
  state = make('b', 'state'),
  card = make('button', 'link'),
  words = make('span', 'words'),
  natural = make('button', 'link natural', 'Get a natural voice'),
  send = button('Send', 'primary', () => S?.ta.form?.requestSubmit()),
  skip = button('Skip', '', () => actions?.skip()),
  show = button('Show it', 'primary', () => S && focus(S)),
  end = button('End', '', () => actions?.end());
card.onclick = () => S && focus(S);
card.title = 'Go to this card';
natural.onclick = () => openSettings('voice');
natural.title = 'The browser’s voice is reading. Install a better one in Settings › Voice';
send.title = 'Send now, without waiting for a pause';
skip.title = 'Stop the reply being read and listen (Esc)';
end.title = 'End voice mode (Alt+Shift+V)';
tape.setAttribute('aria-hidden', 'true');
const head = make('div', 'head'),
  acts = make('div', 'acts'),
  line = make('div', 'words-box');
head.append(state, card, natural);
acts.append(send, skip, show, end);
line.append(words);
el.append(tape, them, you, head, line, acts);
document.body.append(el);

let S: Session | undefined,
  now = VoiceState.Listening,
  actions: DeckActions | undefined,
  timer = 0;

const ICONS: Partial<Record<VoiceState, string>> = {
  [VoiceState.Listening]: ICON.mic,
  [VoiceState.Transcribing]: ICON.pencil,
  [VoiceState.Speaking]: ICON.voice,
}; // the others wait on something: a spinner (chrome.css)
const label = (S: Session): Record<VoiceState, string> => ({
  [VoiceState.Downloading]: 'Getting speech ready',
  [VoiceState.Listening]: 'Listening',
  [VoiceState.Transcribing]: 'Writing it down',
  [VoiceState.Waiting]: S.asks.size ? 'Waiting for your answer' : `${who(S.backend)} is working`,
  [VoiceState.Speaking]: `${who(S.backend)} is speaking`,
});
/** What stands in for words until there are some. */
const HINTS: Partial<Record<VoiceState, string>> = {
  [VoiceState.Downloading]: 'Your browser is downloading its speech pack, just this once.',
  [VoiceState.Listening]: 'Talk. A pause sends it.',
};

/** Show words in the deck: the agent's, yours, or `quiet` ones that nobody said (a hint, what it's doing). Yours have
 *  the color of your track. */
function say(text: string, whose: 'agent' | 'you' | 'quiet') {
  if (words.textContent !== text) words.textContent = text;
  words.dataset.whose = whose;
}

/** Open the deck for a card. */
export function openDeck(session: Session, does: DeckActions) {
  S = session;
  actions = does;
  marks.length = 0;
  drawn = '';
  say('', 'quiet');
  them.textContent = who(session.backend);
  natural.hidden = true;
  // only where there's a better voice to get, and you haven't picked the browser's yourself
  void Promise.all([speaksLocally(), localVoices()]).then(([local, have]) => {
    natural.hidden = local || have.speak || !have.speech;
  });
  el.hidden = false;
  document.body.classList.add('has-voice');
  clearInterval(timer);
  timer = window.setInterval(tick, reducedMotion() ? STILL_MS : STEP_MS);
}

/** Voice mode moved on to `next`. */
export function deckState(next: VoiceState) {
  if (!S) return;
  const hint = HINTS[next];
  if (hint)
    say(hint, 'quiet'); // the other states keep the words on show: what you said, while it's worked on
  else if (words.dataset.whose === 'quiet') say('', 'quiet');
  now = next;
  el.dataset.state = next;
  render();
}

/** What you've said so far this turn. */
export const deckWords = (said: string) => said && say(said, 'you');

export function closeDeck() {
  clearInterval(timer);
  S = actions = undefined;
  el.hidden = true;
  document.body.classList.remove('has-voice');
}

let drawn = '';
/** The label, title and buttons for the state it's in; run on every tick, since a card's title and what it asks change
 *  under it, so it only touches the page when something did. */
function render() {
  if (!S) return;
  const asks = now === VoiceState.Waiting && S.asks.size > 0,
    key = [now, asks, S.title, S.backend].join('\n');
  if (key === drawn) return;
  drawn = key;
  state.innerHTML = ICONS[now] ?? (asks ? '' : '<i class="spinner"></i>');
  state.append(label(S)[now]);
  el.classList.toggle('asks', asks);
  card.textContent = S.title;
  send.hidden = now !== VoiceState.Listening;
  skip.hidden = now !== VoiceState.Speaking;
  show.hidden = !asks;
}

// what the agent is doing, in the deck's words and as a mark on the tape
const DOING: Record<string, string> = { read: 'Reading', edit: 'Editing', write: 'Writing', run: 'Running' };
onToolCall((session, act, name, arg) => {
  if (session !== S) return;
  tool = act && act in DOING ? act : 'other';
  if (now === VoiceState.Waiting) say(`${act && act in DOING ? DOING[act] : name} ${arg}`.trim(), 'quiet');
});

/* ---------- the tape ---------- */

const STEP_MS = 60, // one column of the tape
  STILL_MS = 600, // with reduced motion it moves on this seldom, each column the loudest since the last
  COLUMN = 4, // px, the gap included
  LOUD = 0.35; // the loudness (RMS) that fills a track
interface Mark {
  them: number; // 0 to 1
  you: number;
  tool?: string;
  second: boolean;
}
const marks: Mark[] = []; // the newest last
let tool: string | undefined, // used since the last column
  second = 0;

const height = (level: number) => Math.min(1, (level / LOUD) ** 0.75);

function tick() {
  if (document.hidden) return;
  const at = Math.floor(performance.now() / 1000),
    said = nowSaying();
  marks.push({ them: height(said?.level() ?? 0), you: height(micLevel()), tool, second: at !== second });
  second = at;
  tool = undefined;
  if (now === VoiceState.Speaking && said) say(said.text, 'agent');
  render();
  draw();
}

/** A token as a color the canvas can paint with: tokens are mixes, which only the page's own CSS resolves. Asked once
 *  per theme, since asking makes the page work out its layout. */
const color = (token: string) => {
  const known = colors.get(token);
  if (known) return known;
  tape.style.color = `var(${token})`;
  const now = getComputedStyle(tape).color;
  colors.set(token, now);
  return now;
};
const colors = new Map<string, string>();
onTheme(() => colors.clear());
const TOOL_COLOR: Record<string, string> = {
  read: '--read-hue',
  edit: '--edit-hue',
  write: '--write-hue',
  run: '--run-hue',
  other: '--muted',
};

let w = 0, // the tape's size, told when it changes rather than asked on every tick
  h = 0;
new ResizeObserver(([entry]) => {
  w = Math.round(entry.contentRect.width);
  h = Math.round(entry.contentRect.height);
}).observe(tape);

function draw() {
  if (!w) return;
  const ratio = devicePixelRatio || 1,
    middle = Math.round(h / 2),
    room = middle - 4; // a track's height, clear of the panel's edge
  if (tape.width !== Math.round(w * ratio) || tape.height !== Math.round(h * ratio)) {
    tape.width = Math.round(w * ratio);
    tape.height = Math.round(h * ratio);
  }
  const g = tape.getContext('2d')!;
  g.setTransform(ratio, 0, 0, ratio, 0, 0);
  g.clearRect(0, 0, w, h);
  marks.splice(0, marks.length - Math.ceil(w / COLUMN));
  const voice = color('--ink'),
    yours = color('--accent'),
    rule = color('--line-2');
  g.fillStyle = rule;
  g.fillRect(0, middle, w, 1);
  marks.forEach((mark, index) => {
    const x = w - (marks.length - index) * COLUMN;
    if (mark.second) {
      g.fillStyle = rule;
      g.fillRect(x, middle - 2, 1, 5);
    }
    if (mark.them > 0.04) {
      g.fillStyle = voice;
      g.fillRect(x, middle - 1 - mark.them * room, COLUMN - 2, mark.them * room);
    }
    if (mark.you > 0.04) {
      g.fillStyle = yours;
      g.fillRect(x, middle + 2, COLUMN - 2, mark.you * room);
    }
    if (mark.tool) {
      g.fillStyle = color(TOOL_COLOR[mark.tool]);
      g.fillRect(x - 2, middle - 5, 6, 11);
    }
  });
}
