// The canvas survives a reload, per project folder. Each feature registers the slice it owns; save() gathers them all
// into one JSON document, restore() hands each slice back to its owner. The document is kept on disk by the server
// (~/.drawa/canvas, internal/layout), so every browser and device that opens the project gets the same canvas and it
// isn't capped by localStorage's room. This browser's localStorage keeps a copy too: it's what a layout saved before
// there was a disk copy is moved over from, and it catches a save the disk didn't get (the page closing mid-request).

import { api, post } from './api';
import { getBlob, putBlob } from './blobs';
import { button, ICON, iconButton, notice, project, toast } from './dom';
import { markStale, onOwner, saving } from './tabs';

interface Part {
  save: () => unknown;
  load?: (value: any, all: Record<string, any>) => unknown;
  phase: number;
}
const parts = new Map<string, Part>();

/** Own a key of the saved layout. `phase` orders restoring: 0 settings, 1 canvas items, 2 things that attach to items (ink). */
export function persist<T>(
  key: string,
  save: () => T,
  load?: (value: T, all: Record<string, any>) => unknown,
  phase = 1,
) {
  parts.set(key, { save, load, phase });
}

/** The localStorage key of this project's layout. */
const KEY = () => `drawa:canvas:${project.root}`;
/** Set while this browser's copy holds a save the disk hasn't confirmed: its value is the disk rev it followed. */
const UNSYNCED = () => `drawa:canvas-unsynced:${project.root}`;
/** Set once this browser's copy has matched the disk's: a copy without it is from before disk saving, its own. */
const SYNCED = () => `drawa:canvas-synced:${project.root}`;

let ready = false,
  restoring = false; // saving before or during restore would drop whatever isn't loaded yet
/** The saved layout is being loaded: what's made now isn't new to the user (placement doesn't move the view). */
export const loading = () => restoring;
let held = false; // the saved layout couldn't be read: saving would replace it with an empty one, so wait for the user
const cache = new Map<string, string | undefined>(); // each slice's JSON as last saved (and slices nobody here owns)
// slices whose loader failed: their saved JSON is written back as it was until the owner's state changes
const broken = new Map<string, { raw: string; base?: string }>();
let written = '',
  rev = ''; // the disk copy this page last read or wrote ('' none yet): a save over any other is refused
/** Save the layout. `only`: just these slices changed (e.g. a pan: the view); the rest are reused from last time. */
export function save(slices?: string[] | Event) {
  if (!ready || restoring || held || !saving()) return;
  const only = Array.isArray(slices) ? slices : undefined; // also used as an event handler (onchange = save)
  for (const [k, p] of parts) if (!only || only.includes(k) || !cache.has(k)) cache.set(k, slice(k, p));
  const json = `{${[...cache]
    .filter(([, j]) => j !== undefined)
    .map(([k, j]) => `${JSON.stringify(k)}:${j}`)
    .join(',')}}`;
  if (json === written) return; // nothing changed (a pan that came back, a click)
  written = json;
  keepHere(json, true);
  // a pan or zoom alone stays in this browser until something else changes: two devices looking around the same
  // canvas would otherwise keep refusing each other's saves (each one's next save is over a copy it didn't read)
  if (!(only?.length === 1 && only[0] === 'view')) toDisk(json);
}
/** This browser's copy (`unsynced`: the disk hasn't confirmed it yet). It's only a fallback now: when it's full,
 *  the disk copy still saves. */
function keepHere(json: string, unsynced: boolean) {
  try {
    localStorage.setItem(KEY(), json);
    if (unsynced) localStorage.setItem(UNSYNCED(), rev);
    else {
      localStorage.removeItem(UNSYNCED());
      localStorage.setItem(SYNCED(), '1');
    }
  } catch {
    localStorage.removeItem(UNSYNCED()); // a stale copy mustn't claim to be newer than the disk's
  }
}

/* ---------- the copy on disk ---------- */
let writing = false,
  next: string | undefined; // what to write once the save under way answers (only the newest is worth writing)
/** Write the layout to disk, one request at a time. A refusal because another browser or device saved since makes
 *  this page stale (it reloads to pick that up, as for another tab). */
async function toDisk(json: string) {
  if (writing) {
    next = json;
    return;
  }
  writing = true;
  try {
    rev = (await post('layout', { layout: json, rev })).rev;
    if (localStorage.getItem(KEY()) === json) keepHere(json, false);
    else if (localStorage.getItem(UNSYNCED()) !== null) localStorage.setItem(UNSYNCED(), rev); // a newer save waits
    full.hidden = true;
  } catch (e) {
    if ((e as { status?: number }).status === 409) markStale();
    else {
      full.firstChild!.textContent = `The canvas isn’t being saved: ${(e as Error).message}`;
      full.hidden = false;
    }
    next = undefined;
  } finally {
    writing = false;
  }
  if (next === undefined) return;
  const later = next;
  next = undefined;
  toDisk(later);
}
const full = notice('');
full.hidden = true;
/** A slice's JSON to save: its owner's state, or what was saved before while its loader failed and nothing changed. */
function slice(k: string, p: Part) {
  const j = JSON.stringify(p.save()),
    b = broken.get(k);
  if (!b) return j;
  b.base ??= j; // what the owner holds right after the failed restore
  if (j === b.base) return b.raw;
  broken.delete(k); // the owner has new state: it wins (the old JSON is in the backup)
  return j;
}
let timer = 0,
  all = false;
/** Save shortly (debounced). `viewOnly`: only the pan/zoom changed, so only the view slice is re-serialized
 *  (ink points, snippets and cards can be big: no need to stringify them on every pan). */
export const saveSoon = (viewOnly = false) => {
  all ||= !viewOnly;
  clearTimeout(timer);
  timer = setTimeout(flush, 400);
};
/** The debounced save: everything when anything moved, only the view after a pan or zoom. */
function flush() {
  timer = 0;
  const f = all;
  all = false;
  save(f ? undefined : ['view']);
}
// a reload or close inside the 400ms would drop the last pan/zoom (or move)
addEventListener('pagehide', () => {
  if (timer) {
    clearTimeout(timer);
    flush();
  }
});

// Two tabs on one project: only the one that owns this server saves (lib/tabs.ts). Another tab's save makes this
// tab's copy out of date; taking over saves what changed here meanwhile.
addEventListener('storage', e => {
  if (e.storageArea === localStorage && e.key === KEY() && project.root && e.newValue !== written) markStale();
});
onOwner(on => {
  if (on) saveSoon();
});

/* ---------- a layout that doesn't load ---------- */
// Each load that restores cleanly keeps a copy of the layout in IndexedDB (the last few different ones), so a layout
// that later fails to load can go back to one that worked. IndexedDB, not localStorage: its room is far bigger, and
// a copy here would eat into the ~5MB every project shares.
const SLOTS = 3;
/** The IndexedDB key of backup slot `i` for this project. */
const slot = (i: number) => `drawa:layout:${project.root}:${i}`;
/** The backup slots, newest first. */
async function backups() {
  const all = await Promise.all([...Array(SLOTS).keys()].map(i => getBlob(slot(i)).catch(() => undefined)));
  return all
    .map((f, i) => ({ i, f: f as File | undefined }))
    .sort((a, b) => (b.f?.lastModified ?? 0) - (a.f?.lastModified ?? 0));
}
/** Keep `raw` as a backup in the oldest slot, unless it's empty or the same as the newest. */
async function backUp(raw: string) {
  const list = await backups();
  if (raw === '{}' || (await list[0].f?.text()) === raw) return;
  await putBlob(slot(list[list.length - 1].i), new File([raw], 'layout', { lastModified: Date.now() }));
}
/** The newest kept layout that isn't `raw` (what failed to load). */
async function previous(raw: string) {
  for (const { f } of await backups()) if (f && (await f.text()) !== raw) return f;
}

let current = '',
  failed = false,
  problem: HTMLElement | undefined;
/** The saved layout (all of it, or a slice: `whole`) didn't load: say so once, and offer the last one that did. */
function fail(raw: string, whole = false) {
  if (problem) return;
  held = whole;
  const fresh = button('Start fresh', '', () => {
    held = false;
    problem!.remove();
    save();
  });
  problem = whole
    ? notice(
        'The saved canvas couldn’t be read, so this one starts empty. It isn’t saved over until you choose.',
        fresh,
      )
    : notice(
        'Part of the saved canvas couldn’t be restored. It’s kept as saved.',
        iconButton(ICON.x, 'Dismiss', () => problem!.remove()),
      );
  putBlob(`drawa:broken:${project.root}`, new File([raw], 'layout')).catch(() => {}); // for rescuing it by hand
  previous(raw)
    .then(f => {
      if (!f) return;
      problem!.insertBefore(
        button('Restore previous canvas', '', async () => {
          held = true; // the page is going: don't save this one over it on the way out
          try {
            localStorage.setItem(KEY(), await f.text());
            localStorage.setItem(UNSYNCED(), rev); // newer than the disk's: the reload loads it and saves it there
          } catch (e) {
            held = whole;
            return toast(`Couldn’t restore it: ${(e as Error).name}`);
          }
          location.reload();
        }),
        problem!.children[1],
      );
      problem!.firstChild!.textContent +=
        ` The canvas from ${new Date(f.lastModified).toLocaleString()} can be restored.`;
    })
    .catch(() => {});
}
/** For loaders: run `f` on each saved entry, so one bad entry doesn't stop the rest (and its slice is kept as saved). */
export function each<T>(list: T[] | undefined, f: (x: T) => unknown) {
  if (!Array.isArray(list)) {
    if (list != null && restoring) failed = true;
    return;
  }
  for (const x of list) {
    try {
      f(x);
    } catch (e) {
      console.error(`restoring ${current}:`, e);
      if (restoring) failed = true;
    }
  }
}

/** The layout to load: the disk's copy, unless this browser has none there yet to move over (a layout from before
 *  disk saving, or the server can't say) or holds a newer save the disk didn't get. Sets `written` to what the
 *  disk holds, so the first save writes whatever differs. */
async function saved() {
  const here = localStorage.getItem(KEY());
  const disk = await api<{ layout: string | null; rev: string }>('layout').catch(() => null);
  if (!disk) return here ?? '{}';
  rev = disk.rev;
  written = disk.layout ?? '';
  const newerHere = here !== null && localStorage.getItem(UNSYNCED()) === disk.rev;
  if (disk.layout === null || newerHere) return here ?? '{}';
  if (disk.layout !== here) {
    // this browser's own canvas from before disk saving, and another browser or device moved theirs over first:
    // keep this one, and offer it back, rather than lose it to the disk's
    if (here !== null && here !== '{}' && localStorage.getItem(SYNCED()) === null) await setAside(here);
    keepHere(disk.layout, false);
  }
  return disk.layout;
}

/** Keep `own` (this browser's canvas, replaced by the disk's) among the backups, and offer to put it back. */
async function setAside(own: string) {
  await backUp(own).catch(() => {});
  const n = notice(
    'This browser had its own canvas from before canvases were saved with the project. The project’s saved canvas ' +
      'is showing instead, and this browser’s is kept.',
    button('Use this browser’s canvas', '', () => {
      held = true; // the page is going: don't save the disk's over it on the way out
      try {
        localStorage.setItem(KEY(), own);
        localStorage.setItem(UNSYNCED(), rev); // newer than the disk's: the reload loads it and saves it there
      } catch (e) {
        held = false;
        return toast(`Couldn’t put it back: ${(e as Error).name}`);
      }
      location.reload();
    }),
    iconButton(ICON.x, 'Dismiss', () => n.remove()),
  );
}

/** Load every slice that was saved, phase by phase (a slice's loader may be async: the next one waits for it). */
export async function restore() {
  let all: Record<string, any> = {};
  const raw = await saved();
  try {
    all = JSON.parse(raw) ?? {};
  } catch (e) {
    console.error('restoring the canvas:', e);
    fail(raw, true);
  }
  restoring = true;
  try {
    for (const [k, v] of Object.entries(all)) if (!parts.has(k)) cache.set(k, JSON.stringify(v)); // no owner here (another version's): keep it
    for (const [key, p] of [...parts].sort((a, b) => a[1].phase - b[1].phase)) {
      if (all[key] === undefined || !p.load) continue;
      current = key;
      failed = false;
      try {
        await p.load(all[key], all);
      } catch (e) {
        console.error(`restoring ${key}:`, e);
        failed = true;
      }
      if (failed) {
        broken.set(key, { raw: JSON.stringify(all[key]) });
        fail(raw);
      }
    }
  } finally {
    restoring = false;
    ready = true;
  }
  if (!problem) backUp(raw).catch(() => {});
  save();
  return all;
}
