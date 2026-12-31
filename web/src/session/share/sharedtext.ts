// Shared windows' plain rules, kept free of the page so sharedtext.check.ts runs them without a browser.

/** Who changed a window recently enough to be "editing" it: their name, when, and how. */
export interface EditMark {
  name: string;
  at: number;
}

export const EDITED_MS = 10 * 60_000; // edited recently: named in the warning on send
export const EDITING_NOW_MS = 5_000; // editing now: marked on their name in the window

/** JSON with every object's keys sorted, so two copies holding the same content give the same bytes. */
export function canonical(value: unknown): string {
  if (Array.isArray(value)) return `[${value.map(canonical).join(',')}]`;
  if (value && typeof value === 'object')
    return `{${Object.keys(value)
      .sort()
      .map(key => `${JSON.stringify(key)}:${canonical((value as Record<string, unknown>)[key])}`)
      .join(',')}}`;
  return JSON.stringify(value ?? null);
}

/** A window's content hash: SHA-256 of its canonical JSON, cut to 128 bits (32 hex characters) for the wire. */
export async function contentHash(content: unknown) {
  const digest = await crypto.subtle.digest('SHA-256', new TextEncoder().encode(canonical(content)));
  return [...new Uint8Array(digest).slice(0, 16)].map(byte => byte.toString(16).padStart(2, '0')).join('');
}

/** The members who edited within `withinMs` of `now`, most recent first. Only edits reach this list, so viewers
 *  never appear; an agent's edits are its member's. */
export const editorsWithin = (marks: EditMark[], now: number, withinMs: number) =>
  marks
    .filter(mark => now - mark.at <= withinMs)
    .sort((a, b) => b.at - a.at)
    .map(mark => mark.name);

/** The warning before a message that references a window others are editing, or '' when nobody else is. */
export function editingWarning(names: string[]) {
  if (!names.length) return '';
  if (names.length === 1) return `${names[0]} is editing this window.`;
  if (names.length === 2) return `${names[0]} and ${names[1]} are editing this window.`;
  const others = names.length - 2;
  return `${names[0]}, ${names[1]} and ${others} other user${others === 1 ? '' : 's'} are editing this window.`;
}

/** The edit that turns `from` into `to`: what's between their common start and end. Small edits stay small, so
 *  an agent rewriting a window doesn't wipe what others type around the part it changed. */
export function textDiff(from: string, to: string) {
  let start = 0;
  while (start < from.length && start < to.length && from[start] === to[start]) start++;
  // never between the halves of an emoji: Yjs writes each as a broken character
  if (start && /[\uD800-\uDBFF]/.test(from[start - 1])) start--;
  let end = 0;
  while (
    end < from.length - start &&
    end < to.length - start &&
    from[from.length - 1 - end] === to[to.length - 1 - end]
  )
    end++;
  if (end && /[\uDC00-\uDFFF]/.test(from[from.length - end])) end--;
  return { at: start, remove: from.length - start - end, insert: to.slice(start, to.length - end) };
}

/** `next` was written from `read`, and the text is `now` by now: `now` with only that change made. Null when others
 *  changed the same part. */
export function rebase(read: string, next: string, now: string) {
  const ours = textDiff(read, next);
  const theirs = textDiff(read, now);
  if (!ours.remove && !ours.insert) return now;
  if (!theirs.remove && !theirs.insert) return next;
  const before = ours.at + ours.remove < theirs.at;
  if (!before && theirs.at + theirs.remove >= ours.at) return null;
  const at = before ? ours.at : ours.at + theirs.insert.length - theirs.remove;
  return now.slice(0, at) + ours.insert + now.slice(at + ours.remove);
}

/** Text in parts of at most `most` characters, cut after a line where there is one, never inside a character. */
export function splitText(text: string, most: number) {
  const parts: string[] = [];
  let rest = text;
  while (rest.length > most) {
    let cut = rest.lastIndexOf('\n', most - 1) + 1;
    if (!cut) cut = /[\uD800-\uDBFF]/.test(rest[most - 1]) ? most - 1 : most;
    parts.push(rest.slice(0, cut));
    rest = rest.slice(cut);
  }
  return [...parts, rest];
}

/** One of the eight presence colours for a member, the same on every page. */
export function colorSlot(name: string) {
  let hash = 0;
  for (const char of name) hash = (hash * 31 + (char.codePointAt(0) ?? 0)) >>> 0;
  return (hash % 8) + 1;
}
