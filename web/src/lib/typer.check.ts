// Voice typing into a box you're typing in too, checked without a browser. Run: cd web && npx --yes tsx src/lib/typer.check.ts
import { typer } from './typer';

/** A text box: `|` marks the cursor, `[` and `]` a selection. */
const box = (text: string) => {
  const from = text.search(/[|[]/),
    to = text.includes('[') ? text.indexOf(']') - 1 : from;
  return {
    value: text.replace(/[|[\]]/g, ''),
    selectionStart: from,
    selectionEnd: to,
    setSelectionRange(start: number, end: number) {
      this.selectionStart = start;
      this.selectionEnd = end;
    },
    dispatchEvent: () => true,
  };
};
type Box = ReturnType<typeof box>;
const show = (b: Box) => `${b.value.slice(0, b.selectionStart)}|${b.value.slice(b.selectionEnd)}`;
/** You type `text` at the cursor. */
const you = (b: Box, text: string) => {
  const at = b.selectionStart;
  b.value = b.value.slice(0, at) + text + b.value.slice(b.selectionEnd);
  b.setSelectionRange(at + text.length, at + text.length);
};
const go = (b: Box, at: number) => b.setSelectionRange(at, at);
const eq = (got: string, want: string, what: string) => {
  if (got !== want) throw new Error(`${what}: got ${JSON.stringify(got)}, want ${JSON.stringify(want)}`);
};

let b = box('Fix|, please'),
  type = typer(b);
type('the');
type('the bug');
eq(show(b), 'Fix the bug|, please', 'each guess replaces the last, at the cursor');

b = box('see [this] now');
typer(b)('that');
eq(show(b), 'see that| now', 'over the selection');

b = box('|');
type = typer(b);
you(b, 'pleas');
type('hello');
eq(show(b), 'pleas| hello', "words that arrive while you type go after it, and don't take your cursor");
you(b, 'e');
type('hello there');
eq(show(b), 'please| hello there', 'and you can finish the word');

b = box('|');
type = typer(b);
type('hello');
you(b, ' (typed)');
type('hello there');
eq(show(b), 'hello there (typed)|', 'typed after the words');

b = box('|');
type = typer(b);
type('hello');
go(b, 0);
you(b, 'Well, ');
go(b, b.value.length);
you(b, '!');
type('hello there');
eq(show(b), 'Well, hello there!|', 'typed on both sides between two guesses');

b = box('|');
type = typer(b);
type('meat at noon');
b.value = 'meet at noon';
go(b, 4);
type('meat at noon on Friday');
eq(show(b), 'meet| at noon on Friday', 'a word you corrected stays corrected');
type('meat at noon on Friday then');
eq(show(b), 'meet| at noon on Friday then', 'and the words after it are still replaced as one');

b = box('|');
type = typer(b);
type('all of this');
b.value = '';
go(b, 0);
type('all of this');
eq(show(b), '|', 'words you deleted stay deleted');
type('all of this instead');
eq(show(b), 'instead|', 'and new ones still come');

b = box('|');
type = typer(b);
type('今天天气');
b.value = '今日天气';
go(b, 2);
type('今天天气很好');
eq(b.value.replace(' ', ''), '今日天气很好', 'without spaces between words too');

console.log('typer: ok');
