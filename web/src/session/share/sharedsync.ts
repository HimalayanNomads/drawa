import { Awareness, removeAwarenessStates } from 'y-protocols/awareness';
import * as Y from 'yjs';
import { post } from '../../lib/api';
import { dropBlob, getBlob, putBlob } from '../../lib/blobs';
import { toast } from '../../lib/dom';
import {
  type SharedFrame,
  SharedOp,
  type SharedPresence,
  type SharedReply,
  SharedRight,
  SharedSide,
  SharedState,
  type SharedUpdate,
  SharedVia,
} from '../../types/shared';
import {
  colorSlot,
  contentHash,
  EDITED_MS,
  EDITING_NOW_MS,
  editingWarning,
  editorsWithin,
  splitText,
  textDiff,
} from './sharedtext';
import { windowHooks } from './sharedwin';
import { hosting, shareState } from './state';

// Shared windows' copies (docs/shared-canvas.md), loaded with the first one (Yjs stays out of the page till then).
// Each window is one Yjs document; the host's server orders the updates and can't read them. An update goes up
// named after the sequence number it was made on (`base`) and is accepted only on the latest; a refused one is kept,
// the missed ones applied, and it goes again: Yjs merges, so nothing typed is lost. A copy that stays behind (or
// can't reach the host) for STALE_MS turns read-only until it has caught up. Each editor reports a content hash at
// most once a second; a copy at the same number with another hash is broken and fetched again from the start.

const BATCH_MS = 100;
const RETRY_MS = 2_000;
const STALE_MS = 2_000;
const HASH_MS = 1_000;
const SAVE_MS = 1_000;
const MAX_PRESENCE = 1_000;
const MAX_UPDATE = 96 << 10; // bytes that go up in one update: the host's server takes 128 KB
const PIECE = 20_000; // characters inserted at once when a bigger change is made again in parts

const REMOTE = Symbol('remote'); // another member's update, applied here
const AGENT = Symbol('agent'); // an agent's edit through canvas_update
const SELF = ''; // this page's own edits, in a copy's edit marks

export interface Copy {
  id: string;
  side: SharedSide;
  title: string;
  owner: string;
  right: SharedRight;
  doc: Y.Doc;
  text: Y.Text;
  awareness: Awareness;
  undo: Y.UndoManager;
  seq: number; // the last of the host's updates applied here
  latest: number; // the highest number heard of
  early: Map<number, SharedUpdate>; // arrived ahead of seq: applied once the ones before them are
  pending: Uint8Array[]; // made here, not sent yet
  pendingVia: SharedVia;
  inflight: Uint8Array | null; // sent, not answered yet
  created: boolean; // the host's own: the host's server has it
  full: boolean; // the host's log takes no more: what's typed here since stays only here, and no more can be
  refusedCreate: boolean; // ...and won't take it: asking again won't change that
  resend: { at: number; text: string; state: Uint8Array } | null; // a change too big for one update: made again once the log is read to `at` (`state`: the copy that had it)
  anew: boolean; // made again from the log or a scratchpad: what's saved under its id isn't an older version of it
  reread: string | null; // the host's own, being read again from the start: the text it had, until it's all there
  mine: Uint8Array | null; // what this copy held when the host's log started over: put back once that's read
  fetching: boolean;
  needFetch: boolean;
  catchUp: Uint8Array[] | null; // the host's own, reloaded: what the server had, to send it what only this copy has
  behindSince: number;
  state: SharedState;
  hash: { n: number; hash: string } | null; // ready to report
  hashedSeq: number; // the number it last hashed at
  hashedAt: number; // and when
  presenceDue: boolean;
  edits: Map<string, number>; // member -> when they last changed it (SELF: this page)
  lastChange: { by: string; via: SharedVia; at: number } | null;
  clients: Map<number, string>; // a Yjs client id -> the member whose presence first claimed it
  rights: Map<string, SharedRight>; // members' rights, as the host's server says with their presence
}

const copies = new Map<string, Copy>();
const offline = { [SharedSide.Host]: false, [SharedSide.Guest]: false };
const busy = { [SharedSide.Host]: false, [SharedSide.Guest]: false };
const timers: Partial<Record<SharedSide, number>> = {};
const hashTimers: Partial<Record<SharedSide, number>> = {};
const saveTimers = new Map<string, number>();

export const copyOf = (id: string) => copies.get(id);

const toBase64 = (bytes: Uint8Array) => {
  let out = '';
  for (let at = 0; at < bytes.length; at += 0x8000) out += String.fromCharCode(...bytes.subarray(at, at + 0x8000));
  return btoa(out);
};
const fromBase64 = (text: string) => Uint8Array.from(atob(text), char => char.charCodeAt(0));

/** Can this side talk to the host now? The host's own: while sharing. A guest's: while connected. */
const reachable = (side: SharedSide) => (side === SharedSide.Host ? hosting() : !!shareState?.guest?.transport);

/** Where a copy stands in the host's log: all of it starts over when the log does. */
const newLog = () => ({
  created: false,
  full: false,
  seq: 0,
  latest: 0,
  early: new Map<number, SharedUpdate>(),
  pending: [],
  inflight: null,
  fetching: false,
  needFetch: false,
  resend: null,
  reread: null,
  mine: null,
  catchUp: null,
  hash: null,
  hashedSeq: 0,
});

/** Make (or return) a window's copy. `state`: the host's own content, saved on this machine. */
export function openCopy(o: {
  id: string;
  side: SharedSide;
  title: string;
  owner: string;
  right: SharedRight;
  state?: Uint8Array;
}) {
  let had = copies.get(o.id);
  if (had && had.side !== o.side && o.side === SharedSide.Host) {
    windowHooks.gone(o.id, ''); // a host you've joined had taken your own window's id
    had = undefined;
  }
  if (had) {
    const unsent = had.pending.length > 0 || !!had.inflight;
    had.right = o.right;
    // what was typed and not sent yet never will be: show what everyone else has
    if (o.side === SharedSide.Guest && o.right !== SharedRight.Edit && unsent) reset(had);
    return copies.get(o.id) ?? had;
  }
  const doc = new Y.Doc();
  if (o.state) Y.applyUpdate(doc, o.state, REMOTE);
  const awareness = new Awareness(doc);
  awareness.setLocalState(null); // present only while the pointer is over it or you're editing (setHere)
  const text = doc.getText('text');
  const copy: Copy = {
    ...o,
    doc,
    text,
    awareness,
    undo: new Y.UndoManager(text, { trackedOrigins: new Set([AGENT]) }), // and the editor's own (sharedcm.ts)
    ...newLog(),
    needFetch: o.side === SharedSide.Guest,
    pendingVia: SharedVia.Hand,
    refusedCreate: false,
    anew: false,
    behindSince: 0,
    state: SharedState.Live,
    hashedAt: 0,
    presenceDue: false,
    edits: new Map(),
    lastChange: null,
    clients: new Map(),
    rights: new Map(),
  };
  watch(copy);
  copies.set(o.id, copy);
  settle(copy);
  schedule(copy.side);
  return copy;
}

function watch(copy: Copy) {
  copy.doc.on('update', (update: Uint8Array, origin: unknown) => {
    save(copy);
    if (origin === REMOTE) return;
    copy.pending.push(update);
    if (origin === AGENT) copy.pendingVia = SharedVia.Agent;
    copy.edits.set(SELF, Date.now());
    schedule(copy.side);
  });
  copy.awareness.on('update', (_: unknown, origin: unknown) => {
    if (origin !== 'local') return;
    copy.presenceDue = true;
    schedule(copy.side);
  });
  copy.awareness.on('change', () => windowHooks.changed(copy.id));
}

/** Drop a window's copy (its window is gone for good, or it stopped being shared with you). */
export function closeCopy(id: string) {
  const copy = copies.get(id);
  if (!copy) return;
  copies.delete(id);
  copy.awareness.destroy();
  copy.undo.destroy();
  copy.doc.destroy();
}

const dirty = new Set<string>(); // changed since their last save
const LATE = 'drawa:shared-late:';
/** What a closing page left for a window (null: nothing, or storage is off). `drop`: it's saved properly now. */
function lateState(id: string, drop = false) {
  try {
    if (drop) localStorage.removeItem(LATE + id);
    return localStorage.getItem(LATE + id);
  } catch {
    return null;
  }
}
/** A closing page can't wait for IndexedDB: what isn't saved yet goes where it's written at once, till the next save. */
function saveLate() {
  for (const id of dirty) {
    const copy = copies.get(id);
    if (!copy || copy.resend || copy.reread !== null) continue;
    try {
      const data = toBase64(Y.encodeStateAsUpdate(copy.doc));
      localStorage.setItem(LATE + id, JSON.stringify({ anew: copy.anew, data }));
    } catch {
      // no room: the save under way may still make it
    }
  }
}
/** The host's own copy of a window as it was last saved here. */
export async function savedState(id: string) {
  const blob = await getBlob(`shared:${id}`);
  const saved = blob && new Uint8Array(await blob.arrayBuffer());
  try {
    const late = JSON.parse(lateState(id) ?? 'null');
    if (!late) return saved;
    const state = fromBase64(late.data);
    return saved && !late.anew ? Y.mergeUpdates([saved, state]) : state;
  } catch {
    return saved;
  }
}

/** The host's own copies keep their content on this machine (IndexedDB), a second after the last change. */
function save(copy: Copy) {
  if (copy.side !== SharedSide.Host || copy.resend || copy.reread !== null) return; // (half read: the copy saved before is whole)
  dirty.add(copy.id);
  clearTimeout(saveTimers.get(copy.id));
  saveTimers.set(
    copy.id,
    window.setTimeout(() => {
      saveTimers.delete(copy.id);
      if (copies.get(copy.id) === copy) store(copy);
    }, SAVE_MS),
  );
}
const savedElsewhere = typeof BroadcastChannel === 'function' ? new BroadcastChannel('drawa:shared-saved') : undefined;
if (savedElsewhere) savedElsewhere.onmessage = ({ data }: MessageEvent<string>) => void reload(data);
/** Save a copy's text, together with what another tab saved there meanwhile. */
async function keep(copy: Copy) {
  const key = `shared:${copy.id}`;
  const write = async () => {
    const late = lateState(copy.id);
    const kept = copy.anew ? undefined : await savedState(copy.id);
    const mine = Y.encodeStateAsUpdate(copy.doc);
    const all = kept ? Y.mergeUpdates([kept, mine]) : mine;
    await putBlob(key, new Blob([all as Uint8Array<ArrayBuffer>]));
    copy.anew = false;
    if (!saveTimers.has(copy.id)) dirty.delete(copy.id);
    if (late === lateState(copy.id)) lateState(copy.id, true);
  };
  await (navigator.locks ? navigator.locks.request('drawa:shared-saved', write) : write()); // one tab at a time
  savedElsewhere?.postMessage(copy.id);
}
let unsaved = false; // said so already
const store = (copy: Copy) =>
  void keep(copy).then(
    () => {
      unsaved = false;
    },
    error => {
      if (!unsaved) toast(`“${copy.title}” can’t be saved in this browser: ${(error as Error)?.message ?? error}`);
      unsaved = true;
    },
  );

/** While nothing is shared, a window's text is only in its saved copy, and another tab may have written there. */
async function reload(id: string) {
  const had = copies.get(id);
  if (had?.side !== SharedSide.Host || hosting() || had.anew || had.resend || had.reread !== null) return;
  const state = await savedState(id).catch(() => undefined);
  if (!state) return;
  if (copies.get(id) === had && !hosting()) Y.applyUpdate(had.doc, state, REMOTE);
}

/** Another tab of this Drawa took over: what's typed here and not saved yet is saved now, for it to read. */
export function handedOver() {
  for (const [id, timer] of saveTimers) {
    clearTimeout(timer);
    const copy = copies.get(id);
    if (copy) store(copy);
  }
  saveTimers.clear();
}

/** This tab reads the host's events from now on (it took over, or lost its place): it didn't see the ones before. */
export function catchUp() {
  for (const copy of copies.values()) {
    if (copy.side !== SharedSide.Host) continue;
    if (!hosting()) void reload(copy.id);
    else if (copy.created) copy.needFetch = true;
  }
  schedule(SharedSide.Host);
  if ([...copies.values()].some(copy => copy.side === SharedSide.Guest)) void guestChanged();
}

/** Whether a window of the host's has the newest text, after asking for it. */
export async function newest(id: string) {
  const copy = copies.get(id);
  if (!copy?.created || !hosting()) return true;
  copy.needFetch = true;
  schedule(copy.side, 0);
  for (let tries = 0; tries < 40; tries++) {
    await wait(100);
    const now = copies.get(id);
    if (!now || !hosting()) return true;
    if (!now.needFetch && !now.fetching && now.latest <= now.seq) return true;
  }
  return false;
}

/* ---------- changes made here ---------- */

/** Mark yourself present in a window (pointer over it, or editing): the others see your name there. */
export function setHere(id: string, here: boolean) {
  const awareness = copies.get(id)?.awareness;
  if (!awareness || here === (awareness.getLocalState() !== null)) return;
  awareness.setLocalState(here ? {} : null);
}

/** May this page change the window now? */
export const editable = (copy: Copy) =>
  copy.right === SharedRight.Edit && copy.state !== SharedState.Stale && !copy.full;

/** The editor counts any line end as one character and Yjs counts each one, so shared text has only \n. */
const plainLines = (text: string) => text.replace(/\r\n?/g, '\n');

/** An agent's new text for a window (canvas_update): only the part that differs changes, as an agent's edit. */
export function agentWrite(id: string, next: string) {
  const copy = copies.get(id);
  if (!copy) throw new Error('That shared window isn’t open here.');
  if (copy.right !== SharedRight.Edit) throw new Error('You can only view this shared window, not change it.');
  if (copy.full) throw new Error('This shared window is full: its host has to stop sharing it and share it again.');
  if (copy.state === SharedState.Stale || copy.resend || copy.needFetch)
    // (half read: the rest would double what's in `next`)
    throw new Error('This shared window is catching up with the host: try again in a moment.');
  write(copy, next, AGENT);
}

/** Turn a copy's text into `next`, in transactions small enough that each one's update can go up. */
function write(copy: Copy, next: string, origin?: symbol) {
  const diff = textDiff(copy.text.toString(), plainLines(next));
  let { at } = diff;
  splitText(diff.insert, PIECE).forEach((piece, index) => {
    copy.doc.transact(() => {
      if (!index && diff.remove) copy.text.delete(at, diff.remove);
      if (piece) copy.text.insert(at, piece);
    }, origin);
    at += piece.length;
  });
}

/** One change here is too big for an update (a long paste, a whole window after the host's server restarted): start
 *  the copy again and make the same change in parts, on the same version of the text it was made on, so what others
 *  wrote since still merges with it. */
function resplit(copy: Copy) {
  const state = Y.encodeStateAsUpdate(copy.doc);
  const fresh = openAgain(copy);
  fresh.resend = { at: copy.seq, text: copy.text.toString(), state };
  if (fresh.resend.at === 0) remake(fresh);
  else fresh.needFetch = true;
  windowHooks.reset(fresh.id);
  schedule(fresh.side);
}

function remake(copy: Copy) {
  const text = copy.resend?.text;
  copy.resend = null;
  if (text !== undefined) write(copy, text);
  save(copy);
}

/** The host's window gets a log of its own again (sharing stopped, the server restarted), and the old one can't be read
 *  to its end any more: a half-read copy takes back the text it had, or its first part is all that's left. */
function startLog(copy: Copy) {
  const half = copy.resend || copy.reread !== null;
  const text = wholeText(copy);
  Object.assign(copy, newLog());
  if (!half) return;
  write(copy, text);
  copy.pending = []; // goes up whole, with the create
  save(copy);
}

/** A copy's text, also while it's being read again from the start. */
export const wholeText = (copy: Copy) => copy.resend?.text ?? copy.reread ?? copy.text.toString();

/** An empty copy in this one's place. */
function openAgain(copy: Copy) {
  const { id, side, title, owner, right, created, resend } = copy;
  closeCopy(id);
  return Object.assign(openCopy({ id, side, title, owner, right }), { created, resend, anew: true });
}

/* ---------- who is here, who is editing ---------- */

export const colorOf = (name: string) => `var(--p-${colorSlot(name)})`;

/** The other members in a window now, and whether each changed it in the last few seconds. */
export function present(copy: Copy) {
  const names = new Set<string>();
  copy.awareness.getStates().forEach((state, client) => {
    const name = (state as { user?: { name?: string } }).user?.name;
    if (client !== copy.doc.clientID && name) names.add(name);
  });
  const now = Date.now();
  return [...names].map(name => ({
    name,
    editing: now - (copy.edits.get(name) ?? 0) <= EDITING_NOW_MS,
    viewer: copy.rights.get(name) === SharedRight.View,
  }));
}

const marks = (copy: Copy) => [...copy.edits].filter(([name]) => name !== SELF).map(([name, at]) => ({ name, at }));

/** The warning before you send a message referencing this window, or '' when nobody else has been editing it. */
export const warningFor = (id: string) => {
  const copy = copies.get(id);
  return copy ? editingWarning(editorsWithin(marks(copy), Date.now(), EDITED_MS)) : '';
};

/* ---------- the host's own windows ---------- */

/** Share a window's text as a new shared window (the host's own). Throws when it can't be saved: the scratchpad it came
 *  from is the only copy then. */
export async function shareNew(id: string, title: string, read: () => string) {
  let first = !copies.has(id);
  const copy = openCopy({ id, side: SharedSide.Host, title, owner: 'host', right: SharedRight.Edit });
  copy.anew = true;
  try {
    // again when it changed while it was being saved
    for (let text: string | undefined; text !== read(); ) {
      const next = read();
      const write = () => {
        copy.text.delete(0, copy.text.length);
        copy.text.insert(0, plainLines(next));
      };
      copy.doc.transact(write, first ? REMOTE : undefined); // its first content goes up whole, with the create
      first = false;
      text = next;
      await keep(copy);
    }
  } catch (error) {
    void removeShared(id);
    throw error;
  }
}

/** Sharing started or stopped on this Drawa: the host's windows are made again on its server, or go quiet. */
export function hostChanged() {
  for (const copy of copies.values()) {
    if (copy.side !== SharedSide.Host) continue;
    copy.refusedCreate = false;
    if (!hosting()) {
      startLog(copy);
      void reload(copy.id); // another tab may have heard more of it
    }
    settle(copy);
  }
  schedule(SharedSide.Host);
}

/** Resolves once the host's server has this window (or after a few seconds): rights can be set from then on. */
export async function whenCreated(id: string) {
  for (let tries = 0; tries < 30 && copies.get(id) && !copies.get(id)!.created; tries++)
    await new Promise(done => setTimeout(done, 100));
}

/** A window's × (once its Undo is gone): the host's own stops being shared and its saved content goes; a guest's
 *  copy is dropped here only (it comes back when the guest reconnects). */
export async function removeShared(id: string) {
  const copy = copies.get(id);
  if (!copy) return;
  closeCopy(id);
  clearTimeout(saveTimers.get(id));
  saveTimers.delete(id);
  dirty.delete(id);
  if (copy.side !== SharedSide.Host) return;
  void dropBlob(`shared:${id}`).catch(() => {});
  lateState(id, true);
  if (copy.created || copy.inflight) await revoke(id, copy.title);
}

let leaving = false;
addEventListener(
  'pagehide',
  () => {
    leaving = true;
    saveLate();
  },
  true,
);
addEventListener('pageshow', () => {
  leaving = false;
});

/** Stop sharing the host's windows that aren't on its canvas (`ids`) any more: the page closed before it could say so. */
export async function removeUnlisted(ids: Set<string>) {
  while (hosting()) {
    const [reply] = await send(SharedSide.Host, [{ op: SharedOp.List }]).catch(() => []);
    if (reply?.windows) {
      for (const { win, title } of reply.windows) if (!ids.has(win) && !copies.has(win)) void revoke(win, title);
      return;
    }
    await wait(RETRY_MS);
  }
}

/** Take a window from its guests on the host's server. It goes on until the server has done it: nothing on this page
 *  shows the window any more, so nobody would see that guests still have it. */
async function revoke(id: string, title: string) {
  for (let tries = 0; hosting(); tries++) {
    // a create still on its way would put it back (a closing page can't wait: removeUnlisted makes up for it)
    while (busy[SharedSide.Host] && !leaving) await wait(BATCH_MS);
    if (copies.has(id)) return; // shared again meanwhile
    const [reply] = await send(SharedSide.Host, [{ op: SharedOp.Remove, win: id }], true).catch(() => []);
    if (reply && (!reply.error || reply.error === 'no such window')) return;
    if (!tries) toast(`Guests may still see “${title}”: taking it from them failed. Trying again.`);
    await wait(RETRY_MS);
  }
}
const wait = (ms: number) => new Promise(done => setTimeout(done, ms));

/* ---------- a guest's windows ---------- */

let listing: number | undefined; // asking for the list again

/** The guest link connected (or reconnected): learn which windows are shared with this guest, and catch up. */
export async function guestChanged() {
  if (!reachable(SharedSide.Guest)) {
    for (const copy of copies.values()) if (copy.side === SharedSide.Guest) settle(copy);
    if (!shareState?.guest)
      for (const copy of [...copies.values()]) if (copy.side === SharedSide.Guest) windowHooks.gone(copy.id, '');
    return;
  }
  for (const copy of copies.values())
    if (copy.side === SharedSide.Guest) {
      copy.needFetch = true; // changes made while the link was down
      settle(copy);
    }
  schedule(SharedSide.Guest);
  clearTimeout(listing);
  const before = new Set(copies.keys()); // one shared while the answer is on its way isn't in it
  const [reply] = await send(SharedSide.Guest, [{ op: SharedOp.List }]).catch(() => [null]);
  if (!reply?.windows) {
    listing = window.setTimeout(guestChanged, RETRY_MS);
    return;
  }
  const listed = new Set(reply.windows.map(info => info.win));
  for (const copy of [...copies.values()])
    if (copy.side === SharedSide.Guest && before.has(copy.id) && !listed.has(copy.id))
      windowHooks.gone(copy.id, copy.title);
  for (const info of reply.windows) {
    const copy = windowHooks.made(info);
    if (!copy) continue;
    copy.latest = Math.max(copy.latest, info.n);
    copy.needFetch = true;
    settle(copy);
  }
  schedule(SharedSide.Guest);
}

/* ---------- the host's events ---------- */

/** One shared-window line from the share feed. */
export function onEvent(line: Record<string, any>) {
  // by id and side: a host you've joined must not reach a window of your own by its id
  const found = copies.get(String(line.win ?? ''));
  const copy = found?.side === line.side ? found : undefined;
  switch (line.type) {
    case 'su':
      if (copy) take(copy, { n: line.n, by: String(line.by ?? ''), via: line.via, data: String(line.data ?? '') });
      break;
    case 'sp':
      if (copy) {
        if (line.right === SharedRight.View || line.right === SharedRight.Edit)
          copy.rights.set(String(line.by), line.right);
        presence(copy, String(line.by ?? ''), String(line.data ?? ''));
      }
      break;
    case 'sh':
      if (copy) compareHash(copy, Number(line.n) || 0, String(line.hash ?? ''));
      break;
    case 'sm': {
      if (line.side !== SharedSide.Guest) break;
      const made = windowHooks.made({
        win: line.win,
        title: String(line.title ?? ''),
        owner: String(line.owner ?? ''),
        right: line.right,
        n: Number(line.n) || 0,
      });
      if (made) {
        made.latest = Math.max(made.latest, Number(line.n) || 0);
        settle(made);
        windowHooks.changed(made.id);
        schedule(made.side);
      }
      break;
    }
    case 'sx':
      if (copy && copy.side === SharedSide.Guest) windowHooks.gone(copy.id, copy.title);
      break;
  }
}

/** Apply the host's updates that are next in line; hold any that came early, and fetch when a gap stays open. */
function take(copy: Copy, update: SharedUpdate) {
  copy.latest = Math.max(copy.latest, update.n);
  if (update.n > copy.seq) copy.early.set(update.n, update);
  drain(copy);
  // a gap with nothing of ours in flight is updates this page missed (dropped events, a reload): fetch them
  if (copy.latest > copy.seq && !copy.inflight) copy.needFetch = true;
  settle(copy);
  schedule(copy.side);
}

/** Apply what came early and is next in line now. */
function drain(copy: Copy) {
  for (let next = copy.early.get(copy.seq + 1); next; next = copy.early.get(copy.seq + 1)) {
    copy.early.delete(next.n);
    apply(copy, next, true);
  }
  for (const n of copy.early.keys()) if (n <= copy.seq) copy.early.delete(n);
}

/** `live`: it just happened (an event, or one a refusal brought), so its member is editing now; a fetched one is
 *  history, and may be this guest's own from before a reload. */
function apply(copy: Copy, update: SharedUpdate, live: boolean) {
  try {
    Y.applyUpdate(copy.doc, fromBase64(update.data), REMOTE);
    copy.catchUp?.push(fromBase64(update.data));
  } catch {
    // not a Yjs update: every page fails on it the same way, so all pass over it. Reading the log again would only
    // meet it again
  }
  copy.seq = update.n;
  if (copy.resend?.at === copy.seq) remake(copy);
  if (update.by) {
    const via = update.via === SharedVia.Agent ? SharedVia.Agent : SharedVia.Hand;
    if (live) copy.edits.set(update.by, Date.now());
    copy.lastChange = { by: update.by, via, at: Date.now() };
  }
  windowHooks.changed(copy.id);
}

/** Another member's presence: their cursor, under the name the host's server gave them (never one they claim). */
function presence(copy: Copy, by: string, data: string) {
  let said: SharedPresence;
  try {
    said = JSON.parse(data);
  } catch {
    return;
  }
  const client = said?.c;
  if (!by || typeof client !== 'number' || client === copy.doc.clientID) return;
  if ((copy.clients.get(client) ?? by) !== by) return; // someone else's id: they can't move another member's cursor
  copy.clients.set(client, by);
  const { awareness } = copy;
  if (said.gone) return removeAwarenessStates(awareness, [client], 'remote');
  const color = colorOf(by);
  const state = {
    user: { name: by, color, colorLight: `color-mix(in oklab, ${color} 22%, transparent)` },
    cursor: cursorOf(said.cursor),
  };
  const had = awareness.states.has(client);
  awareness.states.set(client, state);
  awareness.meta.set(client, { clock: (awareness.meta.get(client)?.clock ?? 0) + 1, lastUpdated: Date.now() });
  awareness.emit('change', [{ added: had ? [] : [client], updated: had ? [client] : [], removed: [] }, 'remote']);
}

/** A cursor from another page, rebuilt from plain numbers (or dropped) so a strange one can't break the editor. */
function cursorOf(cursor: unknown) {
  const position = (raw: unknown) => {
    const json = raw as {
      type?: { client?: unknown; clock?: unknown };
      item?: { client?: unknown; clock?: unknown };
      tname?: unknown;
    };
    const id = (part?: { client?: unknown; clock?: unknown }) =>
      part && Number.isInteger(part.client) && Number.isInteger(part.clock) ? part : null;
    if (!json || typeof json !== 'object' || (!id(json.item) && !id(json.type) && json.tname !== 'text')) return null;
    try {
      return Y.createRelativePositionFromJSON({
        item: id(json.item) ?? undefined,
        type: id(json.type) ?? undefined,
        tname: json.tname === 'text' ? 'text' : undefined, // the end of the text is named by it alone
        assoc: (json as { assoc?: unknown }).assoc === -1 ? -1 : 0,
      });
    } catch {
      return null;
    }
  };
  const pair = cursor as { anchor?: unknown; head?: unknown } | null;
  const anchor = position(pair?.anchor);
  const head = position(pair?.head);
  return anchor && head ? { anchor, head } : null;
}

async function compareHash(copy: Copy, n: number, hash: string) {
  if (n > copy.seq) {
    copy.latest = Math.max(copy.latest, n);
    copy.needFetch ||= !copy.inflight;
    settle(copy);
    return schedule(copy.side);
  }
  if (n !== copy.seq || copy.pending.length || copy.inflight) return; // ours has changes theirs can't have yet
  const mine = await contentHash(copy.doc.toJSON());
  if (mine === hash || n !== copy.seq || copy.pending.length || copy.inflight) return;
  if (restarted.get(copy.id) === n) return; // read again at this number already: it's the other copy that's wrong
  restarted.set(copy.id, n);
  reset(copy);
}
const restarted = new Map<string, number>(); // window -> the number a hash last made its copy start again at

/** The host's log began again (sharing stopped and started): read it from the start, keeping what only this copy has. */
function startOver(copy: Copy) {
  const mine = copy.resend?.state ?? copy.mine ?? Y.encodeStateAsUpdate(copy.doc);
  const fresh = reset(copy);
  if (fresh) fresh.resend = null;
  if (fresh && copy.right === SharedRight.Edit) fresh.mine = mine;
}

/** Add what the copy before this one held and the log doesn't have, to go up as a change made here. Only when it's the
 *  same text's history: a scratchpad shared again under its id is a new one, and both would show. */
function putBack(copy: Copy) {
  const mine = copy.mine!;
  copy.mine = null;
  const here = Y.decodeStateVector(Y.encodeStateVector(copy.doc));
  const before = Y.decodeStateVector(Y.encodeStateVectorFromUpdate(mine));
  if ([...before.keys()].some(client => here.has(client))) Y.applyUpdate(copy.doc, mine);
}

/** This copy is broken (another editor's hash differs at the same number): start again from the host's log. */
function reset(copy: Copy) {
  if (copies.get(copy.id) !== copy) return;
  const fresh = openAgain(copy);
  fresh.needFetch = true;
  if (copy.side === SharedSide.Host) fresh.reread = wholeText(copy);
  windowHooks.reset(fresh.id);
  return fresh;
}

/* ---------- the batch to the host ---------- */

/** Is the copy behind? Stale (read-only) once it has been behind for STALE_MS. */
function settle(copy: Copy) {
  let next = SharedState.Live;
  if (copy.side === SharedSide.Host && (!hosting() || copy.refusedCreate)) next = SharedState.Unshared;
  else {
    const behind =
      !reachable(copy.side) ||
      offline[copy.side] ||
      copy.latest > copy.seq ||
      copy.needFetch ||
      (copy.side === SharedSide.Host && !copy.created);
    if (!behind) copy.behindSince = 0;
    else copy.behindSince ||= Date.now();
    if (behind && Date.now() - copy.behindSince >= STALE_MS) next = SharedState.Stale;
  }
  if (next !== copy.state) {
    copy.state = next;
    windowHooks.changed(copy.id);
  }
}
setInterval(() => {
  for (const copy of copies.values()) {
    settle(copy);
    // "editing" marks fade: redraw while one could still be showing
    if ([...copy.edits.values()].some(at => Date.now() - at <= EDITING_NOW_MS + 1_000)) windowHooks.changed(copy.id);
  }
}, 500);

function schedule(side: SharedSide, wait = BATCH_MS) {
  if (timers[side] !== undefined) return;
  timers[side] = window.setTimeout(() => {
    timers[side] = undefined;
    void flush(side);
  }, wait);
}

/** One request to the host's server outside the batch (a list, a rights change). */
export const request = (side: SharedSide, frames: SharedFrame[]) => send(side, frames);

async function send(side: SharedSide, frames: SharedFrame[], keepalive = false): Promise<SharedReply[]> {
  const answer = await post('share', { op: 'shared', as: side === SharedSide.Host ? 'host' : '', frames }, keepalive);
  return Array.isArray(answer.replies) ? answer.replies : [];
}

type Handler = (reply: SharedReply | null) => void;

/** Everything this side has to say, as one request: creates, fetches, updates, presence and hashes. */
async function flush(side: SharedSide) {
  if (busy[side] || !reachable(side)) return;
  busy[side] = true; // before the hashing's await: one batch at a time, or frames would go twice
  const frames: SharedFrame[] = [];
  const handlers: Handler[] = [];
  let failed = false;
  try {
    await prepareHashes(side);
    for (const copy of [...copies.values()]) if (copy.side === side) framesFor(copy, frames, handlers);
    // nothing to say, but the last request failed: ask for anything, or it would stay offline till something changes
    if (!frames.length && offline[side]) frames.push({ op: SharedOp.List });
    if (!frames.length) return;
    const replies = await send(side, frames);
    handlers.forEach((handler, index) => handler(replies[index] ?? null));
  } catch {
    failed = true;
    handlers.forEach(handler => handler(null));
  } finally {
    busy[side] = false;
  }
  if (offline[side] !== failed) {
    offline[side] = failed;
    for (const copy of copies.values()) if (copy.side === side) settle(copy);
  }
  if ([...copies.values()].some(copy => copy.side === side && (failed || wants(copy))))
    schedule(side, failed ? RETRY_MS : BATCH_MS);
}

const unsent = (copy: Copy) => copy.pending.length > 0 && copy.right === SharedRight.Edit && !copy.full;

const wants = (copy: Copy) =>
  (copy.side === SharedSide.Host && !copy.created && !copy.refusedCreate) ||
  copy.needFetch ||
  unsent(copy) ||
  copy.presenceDue ||
  !!copy.hash;

/** Hash the copies that are settled and changed since they last reported, at most once a second each. */
async function prepareHashes(side: SharedSide) {
  for (const copy of copies.values()) {
    const settled = !copy.pending.length && !copy.inflight && !copy.needFetch && copy.latest <= copy.seq;
    if (copy.side !== side || copy.right !== SharedRight.Edit || !settled || copy.seq === 0) continue;
    if (copy.hashedSeq === copy.seq) continue;
    if (Date.now() - copy.hashedAt < HASH_MS) {
      // the last change of a burst is checked too, once the second is over
      hashTimers[side] ??= window.setTimeout(() => {
        hashTimers[side] = undefined;
        schedule(side, 0);
      }, HASH_MS);
      continue;
    }
    const n = copy.seq;
    copy.hash = { n, hash: await contentHash(copy.doc.toJSON()) };
    copy.hashedSeq = n;
    copy.hashedAt = Date.now();
  }
}

function framesFor(copy: Copy, frames: SharedFrame[], handlers: Handler[]) {
  const { early } = copy; // each log has its own
  const add = (frame: SharedFrame, handler: Handler) => {
    frames.push({ win: copy.id, ...frame });
    // (a copy made again meanwhile, or one on a new log, has nothing to do with what was asked before)
    handlers.push(reply => copies.get(copy.id) === copy && copy.early === early && handler(reply));
  };
  if (copy.side === SharedSide.Host && !copy.created) {
    if (copy.inflight || copy.refusedCreate) return;
    const whole = Y.encodeStateAsUpdate(copy.doc);
    copy.inflight = whole;
    copy.pending = []; // in `whole`; what's typed while it goes up queues behind it
    const big = whole.length > MAX_UPDATE; // made empty then, and filled in parts (unless the server has it already)
    add({ op: SharedOp.Create, title: copy.title, data: big ? '' : toBase64(whole) }, reply =>
      created(copy, reply, big),
    );
    return;
  }
  if (copy.needFetch && !copy.fetching && !copy.inflight) {
    copy.fetching = true;
    add({ op: SharedOp.Fetch, after: copy.seq }, reply => fetched(copy, reply));
  } else if (unsent(copy) && !copy.inflight && !copy.fetching) {
    let count = 0;
    for (let size = 0; count < copy.pending.length; count++) {
      size += copy.pending[count].length;
      if (size > MAX_UPDATE) break;
    }
    if (!count) return resplit(copy);
    const merged = Y.mergeUpdates(copy.pending.splice(0, count));
    const via = copy.pendingVia;
    if (!copy.pending.length) copy.pendingVia = SharedVia.Hand;
    copy.inflight = merged;
    add({ op: SharedOp.Update, base: copy.seq, data: toBase64(merged), via }, reply => updated(copy, reply, via));
  }
  if (copy.presenceDue) {
    copy.presenceDue = false;
    const local = copy.awareness.getLocalState() as { cursor?: unknown } | null;
    const said: SharedPresence = local
      ? { c: copy.doc.clientID, cursor: local.cursor ?? undefined }
      : { c: copy.doc.clientID, gone: true };
    const data = JSON.stringify(said);
    if (data.length <= MAX_PRESENCE) add({ op: SharedOp.Presence, data }, () => {});
  }
  if (copy.hash) {
    const { n, hash } = copy.hash;
    copy.hash = null;
    add({ op: SharedOp.Hash, n, hash }, () => {});
  }
}

function created(copy: Copy, reply: SharedReply | null, big: boolean) {
  copy.inflight = null;
  if (!reply || reply.error) {
    if (reply?.error && reply.error !== 'sharing has stopped') {
      copy.refusedCreate = true;
      settle(copy);
      toast(`Couldn’t share “${copy.title}”: ${reply.error}`);
    }
    return;
  }
  copy.created = true;
  if (reply.exists) {
    // the host's server already had it (this page reloaded): read what it has, then send what only this copy holds
    Object.assign(copy, { seq: 0, needFetch: true, catchUp: [] });
  } else copy.seq = copy.latest = reply.n ?? 0;
  if (big && !reply.exists) return resplit(copy);
  settle(copy);
}

function fetched(copy: Copy, reply: SharedReply | null) {
  copy.fetching = false;
  if (!reply) return;
  if (reply.error) return refused(copy, reply);
  if (reply.reset) return startOver(copy);
  for (const update of reply.updates ?? []) if (update.n === copy.seq + 1) apply(copy, update, false);
  drain(copy); // events that overtook this answer
  copy.latest = Math.max(copy.seq, reply.latest ?? 0, ...copy.early.keys());
  copy.needFetch = !!reply.more || copy.latest > copy.seq;
  if (!copy.needFetch && copy.reread !== null) {
    copy.reread = null;
    save(copy);
  }
  if (!copy.needFetch && copy.resend) {
    copy.mine = copy.resend.state; // the log ends before `at`: it began again
    copy.resend = null;
  }
  if (!copy.needFetch && copy.mine) putBack(copy);
  if (!copy.needFetch && copy.catchUp) {
    const server = copy.catchUp.length ? Y.encodeStateVectorFromUpdate(Y.mergeUpdates(copy.catchUp)) : undefined;
    const missing = Y.encodeStateAsUpdate(copy.doc, server);
    const { structs, ds } = Y.decodeUpdate(missing);
    if (structs.length || ds.clients.size) copy.pending.push(missing);
    copy.catchUp = null;
  }
  settle(copy);
}

function updated(copy: Copy, reply: SharedReply | null, via: SharedVia) {
  const sent = copy.inflight;
  copy.inflight = null;
  if (!reply) {
    if (sent) copy.pending.unshift(sent); // not answered: it goes again
    return;
  }
  if (reply.error === 'stale') {
    if (sent) copy.pending.unshift(sent);
    if (via === SharedVia.Agent) copy.pendingVia = via;
    if (reply.reset) return startOver(copy);
    for (const update of reply.updates ?? []) take(copy, update);
    copy.latest = Math.max(copy.latest, reply.latest ?? 0);
    if (copy.latest > copy.seq) copy.needFetch = true;
    return settle(copy);
  }
  if (reply.error === 'this shared window is full') {
    if (sent) copy.pending.unshift(sent); // (not taken back: this may be the only place it is)
    copy.full = true;
    toast(`“${copy.title}” is full: your last change is only on this page`);
    return windowHooks.changed(copy.id);
  }
  if (reply.error) return refused(copy, reply);
  copy.seq = reply.n ?? copy.seq;
  copy.latest = Math.max(copy.latest, copy.seq);
  take(copy, { n: copy.seq, by: '', via, data: '' }); // applies what came early behind it
}

/** The host refused a frame for good: the window is gone, the right changed, or the update can't be taken. */
function refused(copy: Copy, reply: SharedReply) {
  const error = reply.error ?? '';
  if (error === 'sharing has stopped') return; // the share state says so next: hostChanged()
  if (copy.side === SharedSide.Host && error === 'no such window') {
    startLog(copy);
    return settle(copy);
  }
  if (copy.side === SharedSide.Guest && (error === 'no such window' || error === 'not a member of that window'))
    return windowHooks.gone(copy.id, copy.title);
  if (error === 'view only') {
    copy.right = SharedRight.View;
    windowHooks.changed(copy.id);
  } else toast(`“${copy.title}”: ${error}`);
  reset(copy); // what this copy holds isn't what the host has: take the host's
}
