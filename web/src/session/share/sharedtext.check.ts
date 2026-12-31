// Shared windows' rules, and Yjs convergence. Run: cd web && pnpm dlx tsx src/session/share/sharedtext.check.ts
import * as Y from 'yjs';
import {
  canonical,
  contentHash,
  EDITED_MS,
  EDITING_NOW_MS,
  editingWarning,
  editorsWithin,
  rebase,
  splitText,
  textDiff,
} from './sharedtext';

const eq = (got: unknown, want: unknown, what: string) => {
  if (JSON.stringify(got) !== JSON.stringify(want))
    throw new Error(`${what}: got ${JSON.stringify(got)}, want ${JSON.stringify(want)}`);
};

// an agent's rewrite keeps what others wrote elsewhere since it read the text, and never replaces it unseen
eq(rebase('a b c', 'a b X', 'NEW a b c'), 'NEW a b X', 'theirs before ours');
eq(rebase('a b c', 'X b c', 'a b c NEW'), 'X b c NEW', 'theirs after ours');
eq(rebase('a b c', 'X b X', 'a b NEW c'), null, 'theirs inside ours');
eq(rebase('a b c', 'a b c X', 'a b c NEW'), null, 'both at the end');
eq(rebase('a b c', 'a X c', 'a b c'), 'a X c', 'nobody else');
eq(rebase('a b c', 'a b c', 'NEW'), 'NEW', 'no change of ours');

// the hash input doesn't depend on key order
eq(
  canonical({ b: 1, a: { d: [2, { y: 1, x: 0 }], c: 'x' } }),
  canonical({ a: { c: 'x', d: [2, { x: 0, y: 1 }] }, b: 1 }),
  'key order',
);

// the warning, for 1, 2, 3 and 5 editors
eq(editingWarning([]), '', 'nobody');
eq(editingWarning(['Prajwol']), 'Prajwol is editing this window.', 'one');
eq(editingWarning(['Prajwol', 'Sita']), 'Prajwol and Sita are editing this window.', 'two');
eq(editingWarning(['Prajwol', 'Sita', 'Ram']), 'Prajwol, Sita and 1 other user are editing this window.', 'three');
eq(editingWarning(['P', 'S', 'R', 'K', 'M']), 'P, S and 3 other users are editing this window.', 'five');

// edited in the last 10 minutes (most recent first) against editing in the last 5 seconds
const now = 1_000_000_000;
const marks = [
  { name: 'Old', at: now - EDITED_MS - 1 },
  { name: 'Earlier', at: now - 8 * 60_000 },
  { name: 'Now', at: now - 1_000 },
];
eq(editorsWithin(marks, now, EDITED_MS), ['Now', 'Earlier'], 'edited recently');
eq(editorsWithin(marks, now, EDITING_NOW_MS), ['Now'], 'editing now');

// an agent's rewrite touches only what changed
eq(textDiff('hello world', 'hello brave world'), { at: 6, remove: 0, insert: 'brave ' }, 'insert');
eq(textDiff('abcabc', 'abc'), { at: 3, remove: 3, insert: '' }, 'delete at the end');
eq(textDiff('is 🔴 now', 'is 🟢 now'), { at: 3, remove: 2, insert: '🟢' }, 'an emoji changes whole');
eq(textDiff('a🔴', 'a🔴🔴'), { at: 3, remove: 0, insert: '🔴' }, 'one more emoji');
eq(textDiff('\u{1F534}', '\u{1F934}'), { at: 0, remove: 2, insert: '\u{1F934}' }, 'a shared second half');
eq(textDiff('same', 'same'), { at: 4, remove: 0, insert: '' }, 'unchanged');

// a long text in parts: nothing lost, none too long, cut after lines, never inside a character
eq(splitText('short', 10), ['short'], 'fits');
eq(splitText('ab\ncd\nefgh', 6), ['ab\ncd\n', 'efgh'], 'after a line');
eq(splitText('aaa😀b', 4), ['aaa', '😀b'], 'not inside a character');
const long = `${'line of text\n'.repeat(4000)}${'x'.repeat(30_000)}`;
eq(splitText(long, 20_000).join('') === long, true, 'nothing lost');
eq(
  splitText(long, 20_000).every(part => part.length <= 20_000),
  true,
  'none too long',
);

// convergence: two copies fed the same updates in different orders hash equal
const updates: Uint8Array[] = [];
const writers = [new Y.Doc(), new Y.Doc(), new Y.Doc()];
writers.forEach((doc, index) => {
  doc.on('update', (update: Uint8Array) => updates.push(update));
  doc.getText('text').insert(0, `writer ${index} `);
});
// concurrent edits on one copy, made after it saw the others
Y.applyUpdate(writers[0], Y.encodeStateAsUpdate(writers[1]));
writers[0].getText('text').insert(3, 'X');
writers[0].getText('text').delete(0, 2);
const forward = new Y.Doc();
const backward = new Y.Doc();
for (const update of updates) Y.applyUpdate(forward, update);
for (const update of [...updates].reverse()) Y.applyUpdate(backward, update);
const [one, two] = await Promise.all([contentHash(forward.toJSON()), contentHash(backward.toJSON())]);
eq(forward.getText('text').toString(), backward.getText('text').toString(), 'same text in any order');
eq(one, two, 'same hash in any order');
eq(one.length, 32, '128 bits on the wire');
console.log('sharedtext: ok');
