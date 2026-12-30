// How a streaming reply turns into speech. Run: cd web && pnpm dlx tsx src/lib/speakable.check.ts
import { lastSentenceEnd, sentences, speakable } from './speakable';

/** Throw unless `got` equals `want`. */
const eq = (got: unknown, want: unknown, what: string) => {
  if (got !== want) throw new Error(`${what}:\n  got  ${JSON.stringify(got)}\n  want ${JSON.stringify(want)}`);
};

const reply = [
  '## Plan',
  'I found **two** problems in `main.go`. See [the docs](https://example.com/docs) or https://example.com.',
  '',
  '- The port is fixed',
  '- The token leaks',
  '',
  '```go',
  'fmt.Println("hi. there.")',
  '```',
  '',
  '| a | b |',
  '|---|---|',
  '| 1 | 2 |',
  '',
  'Should I fix both?',
].join('\n');

eq(
  speakable(reply, true),
  'Plan. I found two problems in main.go. See the docs or a link. The port is fixed. The token leaks. The code is on screen. There is a table on screen. Should I fix both? ',
  'a whole reply',
);

// streaming: what was taken as finished sentences at any point is never changed by what streams after it
const whole = speakable(reply, true);
let taken = 0;
for (let length = 1; length <= reply.length; length++) {
  const text = speakable(reply.slice(0, length), false),
    end = lastSentenceEnd(text, taken);
  if (end > taken) {
    eq(text.slice(0, end), whole.slice(0, end), `taken at ${length} characters`);
    taken = end;
  }
}
eq(taken > whole.indexOf('The token leaks.'), true, 'took sentences as they finished');

// an unfinished code block says it's there once, and reads none of the code
eq(speakable('Here:\n```js\nconst a = 1;\nconst b', false), 'Here: The code is on screen. ', 'open fence');
// a decimal or an abbreviation mid-stream isn't a sentence end until something follows it
eq(lastSentenceEnd('It costs 3.5', 0), 0, 'decimal');
eq(lastSentenceEnd('Done. Next', 0), 5, 'sentence then more');

// pieces for the voice: cut only where a space or a line break follows the punctuation
eq(
  sentences('Edit main.go and set version 3.5 in .env at 10:30. Then run it: done!\nNext line').join(' | '),
  'Edit main.go and set version 3.5 in .env at 10:30. | Then run it: | done! | Next line',
  'pieces',
);

console.log('speakable: ok');
