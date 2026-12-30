// Words typed into a text box while you may be typing in it too: only what was put there last is ever replaced.

type Box = Pick<
  HTMLTextAreaElement,
  'value' | 'selectionStart' | 'selectionEnd' | 'setSelectionRange' | 'dispatchEvent'
>;

// (not every language puts spaces between words.) Made on first use: built when this module loads, it would stop
// the whole page in a browser without it. ponytail: there (Firefox before 125) words are split at spaces, so text
// with none, like Chinese, is one word to it; drop the fallback once every browser Drawa supports has Segmenter.
let segments: Intl.Segmenter | undefined;
const wordEnds = (text: string) => {
  if (!('Segmenter' in Intl)) return [...text.matchAll(/\S+/g)].map(word => word.index + word[0].length);
  segments ??= new Intl.Segmenter(undefined, { granularity: 'word' });
  return [...segments.segment(text)].filter(part => part.isWordLike).map(part => part.index + part.segment.length);
};

/** Types at the cursor (over the selection) of `box`, replacing the last words each time: `type(words)` puts the latest
 *  guess there. What you type or change meanwhile stays: words you've changed are yours, and only later ones are added. */
export function typer(box: Box) {
  let start = box.selectionStart,
    typed = box.value.slice(start, box.selectionEnd), // what the next words replace, from `start`
    last = box.value, // the box as we left it
    heard = '',
    kept = 0; // how many words at the front of what's heard you've changed
  /** Find our words again after you've typed: before them, after them, or in them. */
  const follow = () => {
    const now = box.value,
      after = last.slice(start + typed.length);
    if (now.endsWith(typed + after)) start = now.length - after.length - typed.length;
    else if (now.startsWith(last.slice(0, start + typed.length))) return;
    else if (typed && now.includes(typed)) start = now.indexOf(typed);
    else {
      kept = wordEnds(heard).length;
      typed = '';
      start = now.endsWith(after) ? now.length - after.length : now.length;
    }
  };
  return (words: string) => {
    if (box.value !== last) follow();
    const fresh = kept ? words.slice(wordEnds(words)[kept - 1] ?? words.length).trimStart() : words,
      before = box.value.slice(0, start),
      end = start + typed.length,
      next = fresh ? (before && !/\s$/.test(before) ? ' ' : '') + fresh : '',
      follows = box.selectionEnd === end && box.value === last; // the cursor goes with the words, unless you've moved it
    /** Where a cursor position is once `next` is in. */
    const moved = (at: number) =>
      follows || (at > start && at < end) ? start + next.length : at <= start ? at : at + next.length - typed.length;
    const from = moved(box.selectionStart),
      to = moved(box.selectionEnd);
    heard = words;
    if (next !== typed) {
      box.value = before + next + box.value.slice(end);
      typed = next;
      box.setSelectionRange(from, to);
    }
    last = box.value;
    box.dispatchEvent(new Event('input')); // the box grows to fit, and the draft is saved (composer.ts)
  };
}
