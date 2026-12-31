// What changed on the canvas between two tool calls of one agent, so it notices what you (or another session) added,
// moved, edited or took away meanwhile. Compared by looking, not by listening: every way of changing the canvas
// counts. ponytail: kept in memory, so the first call after a page reload reports nothing; windows that change by
// themselves (files, commands, agents, git) are left out.
import type { Session } from '../../types/session';
import { strokeRect } from '../ink/inksel';
import { type Stroke, strokes } from '../ink/stroke';
import { kindOf } from './drawfind';
import { items, rect, shortId } from './items';
import { readItem } from './refs';
import { titleOf } from './window';

const WATCHED = ['note', 'doc', 'diagram', 'sketch', 'snippet', 'image', 'preview', 'group', 'session', 'shared'];
const READ = ['note', 'doc', 'diagram', 'snippet', 'shared']; // their text is on the page: cheap to compare
const MAX_NAMED = 8; // per kind of change

/** One thing on the canvas at one moment. */
interface Seen {
  /** What it's part of when named: its drawing's id, or its own. */
  part: string;
  name: string;
  x: number;
  y: number;
  /** Everything else about it that counts as an edit. */
  look: string;
}
type Canvas = Map<string, Seen>;
const lastSeen = new WeakMap<Session, Canvas>();
const running = new WeakMap<Session, number>();

const quoted = (text: string) => (text ? ` ${JSON.stringify(text.replace(/\s+/g, ' ').slice(0, 40))}` : '');
/** How a drawing is named: by its own text, and the window it's on. */
function strokeName(stroke: Stroke) {
  const on = stroke.host?.closest<HTMLElement>('.item');
  return `${kindOf(stroke)}${quoted(stroke.t ?? '')}${on ? ` on ${on.dataset.kind} ${shortId(on.dataset.id ?? '')}` : ''}`;
}

/** The canvas as it is now. */
async function look(): Promise<Canvas> {
  const seen: Canvas = new Map();
  for (const stroke of strokes) {
    if (!stroke.id) continue;
    const { x, y, w, h } = strokeRect(stroke);
    const { c, s, t, f, solid, hand } = stroke;
    seen.set(stroke.id, {
      part: stroke.g ?? stroke.id,
      name: strokeName(stroke),
      x,
      y,
      look: JSON.stringify([c, s, t, !!f, !!solid, !!hand, Math.round(w), Math.round(h)]),
    });
  }
  const shown = items().filter(item => item.dataset.id && WATCHED.includes(item.dataset.kind ?? ''));
  const spots = shown.map(rect); // layout read once, before anything waits
  await Promise.all(
    shown.map(async (item, index) => {
      const kind = item.dataset.kind!,
        id = item.dataset.id!,
        title = kind === 'session' ? '' : titleOf(item); // a session's changes by itself
      const text = READ.includes(kind) ? ((await readItem(item).catch(() => null))?.text ?? '') : '';
      seen.set(id, { part: id, name: `${kind}${quoted(title)}`, ...spots[index], look: title + text });
    }),
  );
  return seen;
}

/** These things in words, the shapes of one drawing together. */
function named(list: Seen[]): string {
  const parts = new Map<string, Seen[]>();
  for (const seen of list) {
    const same = parts.get(seen.part);
    if (same) same.push(seen);
    else parts.set(seen.part, [seen]);
  }
  const words = [...parts].map(([id, seen]) => {
    if (seen.length === 1) return `${seen[0].name} (${shortId(id)})`;
    const titled = seen.find(one => one.name.includes('"')); // told by one of its texts
    return `drawing${titled ? ` with ${titled.name}` : ''} (${shortId(id)}, ${seen.length} shapes)`;
  });
  return words.length > MAX_NAMED
    ? `${words.slice(0, MAX_NAMED).join(', ')} and ${words.length - MAX_NAMED} more`
    : words.join(', ');
}
/** The difference between two moments, or '' when there's none. */
function difference(before: Canvas, now: Canvas): string {
  const removed = [...before].filter(([id]) => !now.has(id)).map(([, seen]) => seen);
  const added: Seen[] = [],
    moved: Seen[] = [],
    edited: Seen[] = [];
  for (const [id, seen] of now) {
    const old = before.get(id);
    if (!old) added.push(seen);
    else if (old.look !== seen.look) edited.push(seen);
    else if (Math.hypot(old.x - seen.x, old.y - seen.y) > 1) moved.push(seen);
  }
  const changes = Object.entries({ Removed: removed, Added: added, Moved: moved, Edited: edited });
  const said = changes.filter(([, list]) => list.length).map(([how, list]) => `${how}: ${named(list)}.`);
  return said.length ? `Changed on the canvas since your last call, not by you: ${said.join(' ')}` : '';
}

/** Run one of this card's canvas calls, and tell what others changed since its last one ('' for nothing). Calls that
 *  overlap skip the comparison: one would report the other's work. */
export async function withChanges<Result>(S: Session, call: () => Promise<Result>): Promise<[Result, string]> {
  const before = lastSeen.get(S),
    alone = !running.get(S);
  running.set(S, (running.get(S) ?? 0) + 1);
  try {
    const news = before && alone ? difference(before, await look()) : '';
    return [await call(), news];
  } finally {
    lastSeen.set(S, await look());
    running.set(S, running.get(S)! - 1);
  }
}
