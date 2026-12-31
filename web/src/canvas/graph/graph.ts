// The work as a graph: session card --action--> its Files window, --run--> its commands window, --plan/ref--> other items.
// Files a session touches are rows in one Files window per session (grouped by folder), not one node each:
// a session that reads 100 files is still one window and one edge. A file becomes its own canvas node only when
// you open it from the file tree. The windows themselves are canvas/graph/sessionwins.ts's; this module draws the arrows.
import { make, perFrame, ping, truncate } from '../../lib/dom';
import { onPrefs, prefs } from '../../lib/prefs';
import { each, loading, persist } from '../../lib/store';
import type { Change } from '../../panels/diff';
import type { Session } from '../../types/session';
import {
  byIds,
  hidden,
  items,
  liveRect,
  nested,
  onCanvas,
  overlaps,
  place,
  placed,
  rect,
  savedRect,
  unhide,
} from '../core/items';
import { anchor, anchored, nearestFree } from '../core/placement';
import { changed, onChange, view, world } from '../core/view';
import { forgetChanges, noteChange } from './clash';
import {
  addRow,
  dropWindows,
  type FileInfo,
  fileInfo,
  fileList,
  paintClash,
  paintFile,
  refreshInspector,
  sortFileRow,
  termNode,
} from './sessionwins';

// what other modules have always imported from here
export { files, pinFile as pin, refreshSelection, savedPos } from './sessionwins';

export type Act = 'read' | 'edit' | 'write' | 'run' | 'plan' | 'made' | 'agent' | 'ref';
const RANK: Act[] = ['plan', 'write', 'edit', 'run', 'agent', 'made', 'read', 'ref']; // which action colors an edge that carries several
interface Edge {
  S: Session;
  target: HTMLElement;
  path: SVGPathElement;
  label: HTMLElement;
  counts: Partial<Record<Act, number>>;
  live: number;
}
interface Pending {
  edge: Edge;
  file?: FileInfo;
  row?: HTMLElement;
  cmd?: HTMLDetailsElement;
  act: Act;
  /** An edit or write to this path, noted for clashes once it succeeds (`live`: just now, not replayed or backlog). */
  change?: { path: string; live: boolean };
}

const edges = new Map<Session, Map<HTMLElement, Edge>>();
const pending = new Map<string, Pending>(); // tool_use id -> what to settle when its result arrives
const svg = document.getElementById('edges') as unknown as SVGSVGElement;
const SVGNS = 'http://www.w3.org/2000/svg';

/* ---------- edges ---------- */
function edge(S: Session, target: HTMLElement): Edge {
  let m = edges.get(S);
  if (!m) edges.set(S, (m = new Map()));
  let e = m.get(target);
  if (!e) {
    const path = document.createElementNS(SVGNS, 'path');
    const label = make('div', 'elabel');
    svg.append(path);
    world.append(label);
    e = { S, target, path, label, counts: {}, live: 0 };
    m.set(target, e);
  }
  return e;
}

const settled = new WeakSet<Edge>(); // edges that have owned their window
/** Color an edge by the strongest thing done along it (write over edit over read) and label it with the counts. */
function paintEdge(e: Edge) {
  // made while its card is folded: put away with the rest. Once: one you take out after that stays out
  if (!settled.has(e) && owned(e)) {
    settled.add(e);
    const { target } = e;
    if (e.S.card.classList.contains('min') && !loading() && onCanvas(target) && !hidden(target) && !target.dataset.home)
      putAway(e.S.card, [target]);
  }
  const act = RANK.find(a => e.counts[a]) ?? 'read';
  e.path.setAttribute('class', `edge ${act}${e.live ? ' live' : ''}`);
  e.label.className = `elabel ${act}${e.live ? ' live' : ''}`;
  e.label.textContent = RANK.filter(a => e.counts[a])
    .map(a => (e.counts[a]! > 1 ? `${a} ×${e.counts[a]}` : a))
    .join(' · ');
}

/** Does this edge move when the view pans or zooms (one end pinned or floating)? */
// a pan or zoom moves only edges with a pinned or floating end (the rest are in world coordinates)
const loose = (e: Edge) => !onCanvas(e.S.card) || !onCanvas(e.target);
onPrefs(() => schedule(false)); // the edits-and-commands setting shows or hides arrows
onChange(viewOnly => {
  if (viewOnly && [...edges.values()].some(m => [...m.values()].some(loose))) schedule(true);
});

let drawing = false,
  moved = false,
  only = true;
/** Recompute every edge's curve from the current card / node positions (next frame, batched). */
export const redraw = () => schedule(false); // no arguments: it's passed around as a callback
/** `viewOnly`: only the view changed, so only edges with a pinned or floating end move, and nothing else on the
 *  canvas is told: a view change already reached every listener (telling them again would loop, once a frame). */
function schedule(viewOnly: boolean) {
  moved ||= !viewOnly;
  only &&= viewOnly;
  if (drawing) return;
  drawing = true;
  requestAnimationFrame(() => {
    const all = !only,
      didMove = moved;
    drawing = false;
    moved = false;
    only = true;
    // every edge measured first, then all written: one layout, not one per edge
    const todo = [...edges.values()]
      .flatMap(m => [...m.values()])
      .filter(e => all || loose(e))
      .map(measure);
    todo.forEach(w => w());
    if (didMove) changed(); // cards or nodes moved: the minimap and the saved layout follow
  });
}

/** Where an edge's curve goes (layout reads only); returns the writes that put it there. */
function measure(e: Edge): () => void {
  // full view covers the canvas: its arrows would only draw over it. Pinned windows keep theirs.
  // (and arrows to windows gathered under their collapsed session: they sit right there)
  const hide =
    e.S.card.classList.contains('full') ||
    e.target.classList.contains('full') ||
    !!e.target.dataset.home ||
    hidden(e.S.card) ||
    hidden(e.target) || // inside a collapsed group, or turned off (a Files or commands window)
    nested(e.target) || // a tab inside its card: the card is right there
    (prefs().sessionActivity === 'hide' && !(e.counts.plan || e.counts.agent || e.counts.ref)); // edits, reads, runs, made
  if (hide)
    return () => {
      e.path.style.display = e.label.style.display = 'none';
    };
  const a = liveRect(e.S.card),
    b = liveRect(e.target);
  const s = onCanvas(e.target) ? 1 : 1 / view.k; // a pinned window isn't scaled with the canvas: its offsets are screen px
  let sx: number, sy: number, tx: number, ty: number, c1x: number, c1y: number, c2x: number, c2y: number;
  // every edge aims at the target window's tab: it stays put as the window grows or collapses (then it's all there is)
  const head = e.target.querySelector<HTMLElement>(':scope > header');
  const hx = head ? b.x + head.offsetLeft * s : b.x,
    hw = head ? head.offsetWidth * s : b.w;
  const below = b.y > a.y + a.h + 20 && b.x + b.w > a.x && b.x < a.x + a.w;
  if (below) {
    // commands-style: leave from the card's bottom edge, down onto the tab
    tx = hx + hw / 2;
    ty = b.y;
    sx = Math.min(Math.max(tx, a.x + 40), a.x + a.w - 40);
    sy = a.y + a.h;
    const d = Math.max(16, (ty - sy) / 2);
    c1x = sx;
    c1y = sy + d;
    c2x = tx;
    c2y = ty - d;
  } else {
    // leave from the side facing the node, at the node's height when possible
    const right = b.x + b.w / 2 >= a.x + a.w / 2;
    sx = right ? a.x + a.w : a.x;
    tx = right ? hx - 4 : hx + hw + 4;
    ty = b.y + (head ? (head.offsetTop + head.offsetHeight / 2) * s : b.h / 2);
    sy = Math.min(Math.max(ty, a.y + Math.min(60, a.h / 2)), a.y + a.h - Math.min(40, a.h / 2)); // a collapsed card: its tab's middle
    const d = Math.max(16, Math.abs(tx - sx) / 2) * (right ? 1 : -1); // a gentle bend: a short lane arrow stays nearly straight
    c1x = sx + d;
    c1y = sy;
    c2x = tx - d;
    c2y = ty;
  }
  const d = `M${sx},${sy} C${c1x},${c1y} ${c2x},${c2y} ${tx},${ty}`;
  const lx = (sx + 3 * c1x + 3 * c2x + tx) / 8,
    ly = (sy + 3 * c1y + 3 * c2y + ty) / 8; // label at the curve's midpoint
  return () => {
    e.path.style.display = e.label.style.display = '';
    e.path.setAttribute('d', d);
    e.label.style.left = `${lx}px`;
    e.label.style.top = `${ly}px`;
  };
}

/* ---------- what chat.ts calls ---------- */
/** Claude read / edited / wrote a file. */
export function touchedFile(S: Session, toolId: string, act: Act, path: string, chg?: Change) {
  const f = fileInfo(path),
    l = fileList(S),
    e = edge(S, l.el);
  const row = l.rows.get(path) ?? addRow(l, f);
  e.counts[act] = (e.counts[act] ?? 0) + 1;
  e.live++;
  if (chg) {
    f.changes.unshift(chg);
    f.add += chg.add;
    f.del += chg.del;
  }
  if (act !== 'read' && f.kind !== 'write') f.kind = act; // write outranks edit outranks read
  paintFile(f);
  row.classList.add('live');
  sortFileRow(l, row);
  paintEdge(e);
  // a transcript replayed on restore is history: it's noted (the tags come back) but warns of nothing
  const live = !S.replaying && S.n > (S.backlog ?? -1);
  pending.set(toolId, { edge: e, file: f, row, act, change: act === 'read' ? undefined : { path, live } });
  redraw();
  refreshInspector(path);
}

type RunCount = { list: HTMLElement; count: HTMLElement; n: number };
const dirty = new Set<RunCount>();
const countSoon = perFrame(() => {
  dirty.forEach(countRuns);
  dirty.clear();
});
/** Recount once a frame: a replayed transcript runs and settles thousands of commands in one go. */
function recount(node: RunCount) {
  dirty.add(node);
  countSoon();
}
/** The commands window's tab count: how many ran, and how many are running or failed (in words, not just color). */
function countRuns(node: RunCount) {
  const running = node.list.querySelectorAll('.tcmd.live').length,
    failed = node.list.querySelectorAll('.tcmd.bad').length;
  node.count.textContent = [
    `${node.n} run${node.n === 1 ? '' : 's'}`,
    running && `${running} live`, // short: the tab also holds the title
    failed && `${failed} failed`,
  ]
    .filter(Boolean)
    .join(' · ');
}

/** How long a command took, as a terminal prompt would say it. */
function took(ms: number) {
  if (ms < 999.5) return `${Math.round(ms)}ms`; // not 1000ms
  if (ms < 59_950) return `${(ms / 1000).toFixed(1)}s`; // below what toFixed rounds up to 60.0
  const s = Math.round(ms / 1000); // whole seconds first, so 119.7s is 2m 0s, not 1m 60s
  return `${Math.floor(s / 60)}m ${s % 60}s`;
}

/** Claude ran a shell command (`description`: what it says the command does, when it says). */
export function ranCommand(S: Session, toolId: string, cmd: string, description?: string) {
  const t = termNode(S),
    e = edge(S, t.el);
  // one expandable row per command: summary = what it's for and its first line, body = a prompt line with the full
  // command, then its output (filled in by settle)
  const row = make('details', 'tcmd live'),
    sum = make('summary'),
    out = make('pre');
  if (description) sum.append(make('span', 'tcmd-d', description));
  sum.append(make('span', 'tcmd-c', cmd.split('\n')[0]));
  out.append(make('span', 'tcmd-p', '$ '), make('span', 'tcmd-cmd', cmd)); // its text stays "$ cmd" for copies and snippets
  row.append(sum, out);
  row.title = cmd;
  // no duration for a replayed transcript or the backlog read on (re)attach: those lines arrive at once.
  // ponytail: such rows show none at all; the transcript's message timestamps could time them
  if (!S.replaying && S.n > (S.backlog ?? -1)) row.dataset.start = String(performance.now());
  t.list.prepend(row);
  while (t.list.children.length > 200) t.list.lastElementChild!.remove(); // ponytail: newest 200 kept
  t.n++;
  recount(t);
  e.counts.run = (e.counts.run ?? 0) + 1;
  e.live++;
  paintEdge(e);
  ping(t.el);
  pending.set(toolId, { edge: e, cmd: row, act: 'run' });
  redraw();
}

/** A command waited for your OK: its time starts now, not when Claude asked. ponytail: one still queued behind
 *  another tool call in the same message also counts that wait */
export function allowed(toolId: string) {
  const row = pending.get(toolId)?.cmd;
  if (row?.dataset.start) row.dataset.start = String(performance.now());
}

/** A tool finished: stop the edge flowing, mark failures. */
const status = (d: HTMLDetailsElement, s: string) => {
  d.classList.remove('live', 'ok', 'bad', 'stopped');
  d.classList.add(s);
};
/** A tool call finished: its edge stops showing it as running, and a command's row gets its output and result. */
export function settle(toolId: string, ok: boolean, output?: string) {
  const p = pending.get(toolId);
  if (!p) return;
  pending.delete(toolId);
  p.edge.live = Math.max(0, p.edge.live - 1);
  paintEdge(p.edge);
  if (p.cmd) {
    status(p.cmd, ok ? 'ok' : 'bad');
    if (output) {
      const text = truncate(output, 20_000);
      p.cmd.querySelector('pre')!.append('\n\n', ok ? text : make('span', 'tcmd-err', text));
    }
    const start = Number(p.cmd.dataset.start);
    if (start) p.cmd.querySelector('summary')!.append(make('span', 'tcmd-t', took(performance.now() - start)));
    recount(termNode(p.edge.S));
  }
  p.row?.classList.remove('live');
  if (p.file && !ok && p.act !== 'read') {
    p.file.kind = 'fail';
    paintFile(p.file);
  }
  // only an edit that happened counts as a change: one you denied, or that failed, changed nothing
  if (ok && p.change && noteChange(p.edge.S, p.change.path, p.change.live).length) paintClash(p.change.path);
}

/** The session's request ended (done, stopped or errored): nothing on its edges is running any more. */
export function requestEnded(S: Session) {
  for (const [id, p] of pending) {
    if (p.edge.S !== S) continue;
    pending.delete(id);
    p.edge.live = 0;
    paintEdge(p.edge);
    if (p.cmd) {
      status(p.cmd, 'stopped');
      recount(termNode(S));
    }
    p.row?.classList.remove('live');
  }
}

/** Card closed: drop its edges, commands and Files windows, and files nothing shows any more. */
export function dropSession(S: Session) {
  requestEnded(S);
  for (const e of edges.get(S)?.values() ?? []) {
    e.path.remove();
    e.label.remove();
  }
  edges.delete(S);
  const shared = forgetChanges(S);
  dropWindows(S);
  shared.forEach(paintClash); // the files it shared with others: the ones left may no longer clash
  // (plan nodes are removed by plan.ts)
  redraw();
}

const owning: Act[] = ['made', 'plan', 'agent'],
  ownedFns: ((card: HTMLElement, el: HTMLElement) => void)[] = [];
/** Run `fn(card, el)` when a card first owns a window it made, planned or ran an agent in (canvas/core/windows.ts
 *  lists it among the card's windows). */
export const onOwned = (fn: (card: HTMLElement, el: HTMLElement) => void) => {
  ownedFns.push(fn);
};
/** Wire any other node to its session (plan documents). */
export function link(S: Session, el: HTMLElement, act: Act) {
  const e = edge(S, el),
    was = owning.some(a => e.counts[a]);
  e.counts[act] = Math.max(1, e.counts[act] ?? 0);
  paintEdge(e);
  redraw();
  if (!was && owning.includes(act)) for (const fn of ownedFns) fn(S.card, el);
}

/* ---------- a session's own windows (Files, commands, plans, what its Claude made) fold with it ---------- */
const owned = (e: Edge) =>
  !!(e.counts.made || e.counts.plan || e.counts.agent) || ['files', 'run'].includes(e.target.dataset.kind ?? '');
/** A card's lane: the windows it owns that are laid out on the canvas (not gathered under its tab). For Tidy. */
export const lane = (card: HTMLElement) =>
  [...edges]
    .filter(([S]) => S.card === card)
    .flatMap(([, m]) => [...m.values()])
    .filter(e => owned(e) && onCanvas(e.target) && !hidden(e.target) && !e.target.dataset.home)
    .map(e => e.target);
/** The card whose lane `el` is in, if any. */
export const ownerOf = (el: HTMLElement) =>
  [...edges].find(([, m]) => {
    const e = m.get(el);
    return !!e && owned(e);
  })?.[0].card;
/** Which of a folded card's `windows` lie on something else among `on` (a group's frame is no obstacle), or on the open card. */
function covering(card: HTMLElement, windows: HTMLElement[], on: HTMLElement[]) {
  const others = on.filter(el => el !== card && !windows.includes(el) && !el.classList.contains('frame')).map(rect);
  if (onCanvas(card)) others.push(savedRect(card));
  return windows.filter(el => onCanvas(el) && others.some(other => overlaps(rect(el), other, 0)));
}
/** A folded card's windows: out of sight, as a collapsed group's are, and counted on its tab. */
function putAway(card: HTMLElement, windows: HTMLElement[]) {
  // you had these overlapping already, maybe with one put away before them: they come back exactly so (a reload has it saved)
  if (!loading()) for (const el of covering(card, windows, items().filter(onCanvas))) el.dataset.over = '1';
  for (const el of windows) {
    el.dataset.hiddenIn = card.dataset.id!;
    el.inert = true;
  }
  countHeld();
}
/** How many windows each folded card holds, on its tab. */
function countHeld() {
  const counts = new Map<string, number>();
  for (const el of items())
    if (el.dataset.hiddenIn) counts.set(el.dataset.hiddenIn, (counts.get(el.dataset.hiddenIn) ?? 0) + 1);
  for (const card of items('session')) {
    if (!card.classList.contains('min')) continue;
    const held = card.querySelector<HTMLElement>(':scope > .win-h .held'),
      count = counts.get(card.dataset.id!) ?? 0,
      text = count ? `${count} item${count === 1 ? '' : 's'}` : '';
    if (held && held.textContent !== text) held.textContent = text;
  }
}
// a window can come back to the page (Undo, an agent's row) after what hid it opened or left: nothing else would show it
onChange(viewOnly => {
  if (viewOnly || loading()) return;
  const found = byIds();
  for (const el of found.values())
    if (el.dataset.hiddenIn && !found.get(el.dataset.hiddenIn)?.classList.contains('min')) unhide(el);
  countHeld();
});
/** They come back where they were; one whose place was taken meanwhile goes to the nearest free spot. */
export function bringBack(card: HTMLElement) {
  const windows = items().filter(el => el.dataset.hiddenIn === card.dataset.id),
    taken = covering(card, windows, placed()).filter(el => !el.dataset.over);
  // the others first, so the moved ones keep clear of them too
  for (const el of [...windows.filter(el => !taken.includes(el)), ...taken]) {
    if (taken.includes(el)) {
      const free = nearestFree(rect(el));
      place(el, free.x, free.y);
    }
    unhide(el);
  }
}
/** A window's collapse button. */
const minBtn = (el: HTMLElement) => el.querySelector<HTMLElement>(':scope > .win-h .minbtn');
document.addEventListener('collapse', ev => {
  const S = [...edges.keys()].find(s => s.card === ev.target),
    min = (ev as CustomEvent<boolean>).detail;
  const target = ev.target as HTMLElement;
  if (!min && target.dataset.kind === 'session') bringBack(target); // (a group opens its own)
  if (!S) return;
  // its windows are put away with it, still where they were, and come back on expand (saved: see 'gathered' below)
  if (min)
    putAway(
      S.card,
      [...edges.get(S)!.values()]
        .filter(e => owned(e) && onCanvas(e.target) && !e.target.classList.contains('full'))
        .map(e => e.target)
        // (in a collapsed group with its card: held by the card from now on)
        .filter(el => !hidden(el) || (!el.hidden && el.dataset.hiddenIn === S.card.dataset.hiddenIn)),
    );
  // a layout saved when they gathered as a stack of tabs under the card instead: back to their places
  for (const e of edges.get(S)!.values()) {
    const t = e.target;
    if (!owned(e) || t.classList.contains('full') || hidden(t) || nested(t)) continue; // (a collapsed group's, or a tab in the card)
    if (!min) {
      if (t.dataset.home && onCanvas(t)) {
        const [x, hy] = t.dataset.home.split(',').map(Number);
        place(t, x, hy);
      }
      delete t.dataset.home;
      if (t.dataset.folded) {
        delete t.dataset.folded;
        if (t.classList.contains('min')) minBtn(t)?.click();
      }
    }
  }
  redraw();
  changed();
});

// a window you drag out of the pile is yours again: it stays where you put it (and its arrow shows again)
document.addEventListener('moved', ev => {
  const t = ev.target as HTMLElement,
    card = anchored(t) && ownerOf(t);
  if (card) anchor(t, card, true); // where you put it, beside where its card is now (placement.ts comeBack)
  if (!t.dataset.home) return;
  delete t.dataset.home;
  redraw();
});
// where gathered windows came from, and which ones the session folded, so expanding after a reload still undoes it
persist(
  'gathered',
  () => {
    const cards = new Set(items('session').map(el => el.dataset.id));
    return Object.fromEntries(
      items()
        .map(el => ({ el, card: cards.has(el.dataset.hiddenIn) ? el.dataset.hiddenIn : undefined }))
        .filter(({ el, card }) => el.dataset.id && (el.dataset.home || el.dataset.folded || card))
        .map(({ el, card }) => [
          el.dataset.id!,
          { home: el.dataset.home, folded: !!el.dataset.folded, card, over: !!el.dataset.over },
        ]),
    );
  },
  (v: Record<string, { home?: string; folded?: boolean; card?: string; over?: boolean }>) => {
    const found = byIds(),
      away = new Map<HTMLElement, HTMLElement[]>();
    each(Object.entries(v ?? {}), ([id, g]) => {
      const el = found.get(id);
      if (!el) return;
      if (g.home) el.dataset.home = g.home;
      if (g.folded) el.dataset.folded = '1';
      if (g.over) el.dataset.over = '1';
      const card = g.card ? found.get(g.card) : undefined; // a card that didn't come back holds nothing
      if (card?.classList.contains('min')) away.set(card, [...(away.get(card) ?? []), el]);
    });
    for (const [card, windows] of away) putAway(card, windows);
    redraw();
  },
  2,
);

/** Links to canvas items a session's Claude made or edited (canvas tools). Replaying the transcript rebuilds file
 *  links, not these, so they're saved with the layout (see session/card/saved.ts). */
export const itemLinks = () =>
  [...edges].flatMap(([S, m]) =>
    [...m.values()]
      .filter(
        e =>
          e.target.dataset.id &&
          (e.counts.made || (e.counts.edit && !['file', 'files', 'run'].includes(e.target.dataset.kind ?? ''))),
      )
      .map(e => ({ cid: S.cid, id: e.target.dataset.id!, acts: (['made', 'edit'] as const).filter(a => e.counts[a]) })),
  );

/** Take one kind of link off a session's edge to a node (e.g. a reference chip removed before sending);
 *  the edge goes away only when nothing else connects them. Without `act`, drop the whole edge. */
export function unlink(S: Session, el: HTMLElement, act?: Act) {
  const e = edges.get(S)?.get(el);
  if (!e) return;
  if (act) delete e.counts[act];
  if (act && Object.keys(e.counts).length) return paintEdge(e);
  e.path.remove();
  e.label.remove();
  edges.get(S)!.delete(el);
  changed();
}

const forgotten: ((el: HTMLElement) => void)[] = [];
/** Run `fn` for every node that leaves the canvas (a message box drops its reference to it). */
export const onForget = (fn: (el: HTMLElement) => void) => {
  forgotten.push(fn);
};

/** A node left the canvas: drop every edge pointing at it. Returns what brings them back (an undone delete), or
 *  puts them on the window that took its place. */
export function forget(el: HTMLElement) {
  const had = [...edges.values()].flatMap(m => m.get(el) ?? []).map(e => ({ S: e.S, counts: { ...e.counts } }));
  for (const S of edges.keys()) unlink(S, el);
  for (const fn of forgotten) fn(el);
  return (to = el) => {
    for (const h of had)
      if (h.S.card.isConnected) {
        const e = edge(h.S, to);
        Object.assign(e.counts, h.counts);
        paintEdge(e);
        if (to !== el && owning.some(act => h.counts[act])) for (const fn of ownedFns) fn(h.S.card, to);
      }
    redraw();
  };
}
