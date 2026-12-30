// A card's windows and agents: the one controller. Every window a session card makes, plans or runs an agent in
// (onOwned from the graph; not its own Files and commands windows) is listed here in the order made, with one of two
// homes the user picks: the canvas (laid out beside the card, the default), or a tab inside the card (the card is one
// more place a window docks to, as the sidebar is: it moves into the card's holder and back with its state intact).
// A new window starts in the home the card's Card Content setting names (cardcontent.ts); after that, nothing moves in
// or out on its own. The card's tabs
// (cardtabs.ts), the Sessions list, the tab's count and Tidy all read and act through here.
import { defineAction, recordActions } from '../../lib/actions';
import { make, perFrame, ping } from '../../lib/dom';
import { only } from '../../lib/only';
import { loading } from '../../lib/store';
import { ItemActionType, type WindowsHomeMove } from '../../types/canvas';
import { type AgentReport, AgentState, CardContent } from '../../types/windows';
import { onOwned, redraw } from '../graph/graph';
import { cardContentOf } from './cardcontent';
import { docked, floating, syncPin } from './dock';
import { exitFull } from './fullview';
import {
  bringToFront,
  bulking,
  byIds,
  holder,
  onCanvas,
  onGone,
  parked,
  place,
  placed,
  rect,
  unhide,
  unholder,
} from './items';
import { openInOwnTab } from './owntab';
import { laneSlot } from './placegeom';
import { anchor, centerOn } from './placement';
import { changed, onChange, world } from './view';
import { expand } from './window';

/** One card's windows. */
type CardWindows = {
  card: HTMLElement;
  /** in the order made (by rank) */
  windows: HTMLElement[];
  /** holds the windows inside the card (made on first use, at the top of the card's body) */
  pane?: HTMLElement;
  /** the window whose tab is selected; none: the chat */
  shown?: HTMLElement;
};

const records = new Map<HTMLElement, CardWindows>(), // card -> its windows
  recordOf = new WeakMap<HTMLElement, CardWindows>(), // window -> its card's record
  ranks = new WeakMap<HTMLElement, number>(),
  agents = new Map<string, AgentReport>(), // by the agent's own key (its Agent call)
  listeners: (() => void)[] = [];
let nextRank = 0;

/** Kinds that are never listed: a card's own Files and commands windows stay a column beside it. */
const OWN_COLUMN = ['files', 'run'];
const listable = (el: HTMLElement) => !OWN_COLUMN.includes(el.dataset.kind ?? '');

/** Tell the views (tabs, pane, count) once a frame, however many changes came in it. */
export const notify = perFrame(() => listeners.forEach(fn => fn()));
/** Run `fn` when any card's windows or agents change (one joined, moved home, was renamed, an agent finished). */
export const onWindowsChange = (fn: () => void) => void listeners.push(fn);

export function recordFor(card: HTMLElement) {
  let record = records.get(card);
  if (!record) records.set(card, (record = { card, windows: [] }));
  return record;
}
/** The pane inside the card that holds its pulled-in windows, made the first time one goes in. */
function paneOf(record: CardWindows) {
  if (record.pane) return record.pane;
  const pane = holder(make('div', 'wpane'));
  pane.hidden = true;
  record.card.querySelector(':scope > .win-b')?.prepend(pane);
  return (record.pane = pane);
}

/** Put `el` among `record`'s windows, in its place by rank (moved there if it was already listed). */
export function enlist(record: CardWindows, el: HTMLElement, rank = nextRank++) {
  const before = recordOf.get(el);
  if (before) before.windows.splice(before.windows.indexOf(el), 1);
  ranks.set(el, rank);
  recordOf.set(el, record);
  nextRank = Math.max(nextRank, rank + 1);
  const index = record.windows.findIndex(other => (ranks.get(other) ?? 0) > rank);
  record.windows.splice(index < 0 ? record.windows.length : index, 0, el);
  notify();
}
/** Off the list for good (deleted, its Undo gone). */
function delist(el: HTMLElement) {
  const record = recordOf.get(el);
  if (!record) return;
  record.windows.splice(record.windows.indexOf(el), 1);
  recordOf.delete(el);
  if (record.shown === el) showTab(record.card, undefined);
  notify();
}

/** The card that made `el`, if it's one of a card's windows. */
export const cardOf = (el: HTMLElement) => recordOf.get(el)?.card;
/** Is `el` a tab inside its card? */
export const inside = (el: HTMLElement) => {
  const pane = recordOf.get(el)?.pane;
  return !!pane && el.parentElement === pane;
};
/** The card's windows on the page (not a closed agent's, nor one deleted while Undo can bring it back), in order. */
export const windowsOf = (card: HTMLElement) => (records.get(card)?.windows ?? []).filter(el => el.isConnected);
/** The card's windows inside it, in order: its tabs after Chat. */
export const tabsOf = (card: HTMLElement) => windowsOf(card).filter(inside);
/** The window whose tab the card shows, if not the chat. */
export const shownIn = (card: HTMLElement) => records.get(card)?.shown;
/** Every card the controller knows (with windows or saved ones still to come), on the page. */
export const knownCards = () => [...records.keys()].filter(card => card.isConnected);

/** Select a tab inside the card: one of its windows, or the chat (`el` undefined). */
export function showTab(card: HTMLElement, el: HTMLElement | undefined) {
  const record = recordFor(card);
  if (el && !inside(el)) return;
  record.shown = el;
  const pane = record.pane;
  if (pane) {
    pane.hidden = !el;
    for (const child of pane.children) child.classList.toggle('wshown', child === el);
  }
  notify();
  changed();
}

/** Moving an element in the page scrolls everything in it back to the top: what puts the windows' scrolled boxes back
 *  (their chats, their code). Every read for the whole batch before any of them moves; none while restoring or
 *  replaying in bulk, where nothing has been scrolled yet. ponytail: a window pulled in behind the chat is laid out
 *  only once its tab shows, so it opens at the top. */
function scrollsIn(list: HTMLElement[]) {
  if (loading() || bulking()) return () => {};
  const boxes = list
    .flatMap(el => [...el.querySelectorAll<HTMLElement>('.win-b, .win-b *')])
    .filter(box => box.scrollTop > 0)
    .map(box => ({ box, top: box.scrollTop }));
  return () => boxes.forEach(({ box, top }) => (box.scrollTop = top));
}

/** Into their card, as tabs (`show(el)`: that one selected too), not recorded: a restore, or a move undo or redo
 *  makes. From the sidebar, the screen or full view, each comes straight in. Returns the ones that moved (not a
 *  card's, already inside or gone: left out). */
function moveAllIn(list: HTMLElement[], show: (el: HTMLElement) => boolean = () => false) {
  // (the one window a tab of its own shows stays put)
  const movable = list.filter(
    el => recordOf.has(el) && !inside(el) && el.isConnected && !(only && el.dataset.id === only),
  );
  if (!movable.length) return movable;
  const scrolled = scrollsIn(movable);
  for (const el of movable) {
    const record = recordOf.get(el)!;
    if (el.classList.contains('full')) exitFull();
    if (docked(el) || floating(el)) {
      el.classList.remove('docked', 'floating');
      syncPin(el);
    }
    expand(el); // a collapsed window would be a tab showing only its tab
    paneOf(record).append(el);
    if (show(el) || record.shown === el) showTab(record.card, el);
    else el.classList.remove('wshown');
  }
  scrolled();
  redraw();
  changed();
  notify();
  return movable;
}
/** Into its card, as a tab (`show`: selected too), not recorded. false: it can't (not a card's, already inside, gone). */
export const moveIn = (el: HTMLElement, show = false) => moveAllIn([el], () => show).length > 0;
/** A window's canvas spot from its styles (kept there while it's inside or pinned): no layout read. */
const spotOf = (el: HTMLElement): [number, number] => [parseFloat(el.style.left) || 0, parseFloat(el.style.top) || 0];

/** The user pulls these into their card: one action, so one undo step that puts each back at its canvas spot. */
function pullInRecorded(list: HTMLElement[], show?: HTMLElement) {
  const spots = list.map(spotOf), // read before any of them moves
    moved = moveAllIn(list, el => el === show).filter(el => el.dataset.id);
  if (!moved.length) return;
  recordActions({
    type: ItemActionType.PullIn,
    ids: moved.map(el => el.dataset.id!),
    spots: moved.map(el => spots[list.indexOf(el)]),
    shown: show && moved.includes(show) ? show.dataset.id : undefined,
  } satisfies WindowsHomeMove);
}
/** Into its card, as a tab (`show`: selected too): the user's move, which undo takes back. */
export const pullIn = (el: HTMLElement, show = false) => pullInRecorded([el], show ? el : undefined);
/** Every window the card made that's on the page into the card, the chat staying in front: one undo step. */
export const pullAllIn = (card: HTMLElement) => pullInRecorded(windowsOf(card));

/** Back onto the canvas, not recorded (a drag out records where it ends, cardtabs.ts): at `spots` (one per window,
 *  in order; a tab dragged out), else in the card's lane (laneSlot, at its own size). The action that says it, if any
 *  window moved. */
export function moveOut(list: HTMLElement[], spots?: [number, number][]): WindowsHomeMove | undefined {
  const out = list.filter(inside);
  if (!out.length) return;
  const record = recordOf.get(out[0])!,
    shown = record.shown && out.includes(record.shown) ? record.shown.dataset.id : undefined,
    from = rect(record.card),
    others = placed().map(rect),
    // every read (the canvas's rects, their sizes) before the first write. Their canvas sizes are kept in their
    // styles while inside (rect() off the canvas); ponytail: one sized by its content (no width style, a note) comes
    // out at its size inside the card
    slots = out.map(el => {
      const size = rect(el),
        given = spots?.[list.indexOf(el)],
        slot = given ? { ...size, x: given[0], y: given[1] } : laneSlot(from, others, size.w, size.h);
      others.push(slot);
      return slot;
    });
  const scrolled = scrollsIn(out);
  out.forEach((el, index) => {
    if (record.shown === el) record.shown = undefined;
    el.classList.remove('wshown');
    world.append(el);
    place(el, slots[index].x, slots[index].y);
    anchor(el, record.card, !!spots?.[list.indexOf(el)]); // dragged out: where you put it; else its lane slot
    bringToFront(el);
  });
  if (record.pane) record.pane.hidden = !record.shown;
  scrolled();
  redraw();
  changed();
  notify();
  const withIds = out.map((el, index) => ({ el, slot: slots[index] })).filter(({ el }) => el.dataset.id);
  return {
    type: ItemActionType.PopOut,
    ids: withIds.map(({ el }) => el.dataset.id!),
    spots: withIds.map(({ slot }): [number, number] => [slot.x, slot.y]),
    shown,
  };
}
/** Every window inside the card back onto its lane, not recorded: it follows from something else (the card closing
 *  or cleared; a closed card's windows are off the page with it). */
export const moveAllOut = (card: HTMLElement) => moveOut(records.get(card)?.windows.filter(inside) ?? []);

const recordPopOut = (action: WindowsHomeMove | undefined) => action?.ids.length && recordActions(action);
/** Back onto the canvas, in the card's lane: the user's move, which undo takes back. */
export const popOut = (el: HTMLElement) => void recordPopOut(moveOut([el]));
/** Every window inside the card back onto its lane: one undo step. */
export const popAllOut = (card: HTMLElement) => void recordPopOut(moveAllOut(card));

// pulled in and popped out as actions: undoing one does the other, at the spots recorded
const windowsByIds = (ids: string[]) => {
  const found = byIds();
  return ids.map(id => found.get(id)).filter((el): el is HTMLElement => !!el);
};
defineAction<WindowsHomeMove>(ItemActionType.PullIn, {
  apply: action => moveAllIn(windowsByIds(action.ids), el => el.dataset.id === action.shown).length > 0,
  invert: action => ({ ...action, type: ItemActionType.PopOut }),
});
defineAction<WindowsHomeMove>(ItemActionType.PopOut, {
  apply: action => {
    const found = byIds(),
      list = action.ids.map(id => found.get(id));
    // positions stay paired with ids: a missing window is a gap, not a shift
    const present = list.filter((el): el is HTMLElement => !!el);
    return !!moveOut(
      present,
      list.flatMap((el, index) => (el ? [action.spots[index]] : [])),
    );
  },
  invert: action => ({ ...action, type: ItemActionType.PullIn }),
});

/** Open what hides `el`, outermost first: the card it's put away with, that card's collapsed group. */
function uncover(el: HTMLElement) {
  const by = el.dataset.hiddenIn && byIds().get(el.dataset.hiddenIn);
  if (by) {
    uncover(by);
    expand(by);
  }
  if (el.dataset.hiddenIn) unhide(el); // what hid it opened, or left, while it was off the page
}
/** Show a window wherever it lives: its tab selected inside its card (the card brought into view), else panned to on
 *  the canvas, or scrolled to in the sidebar; then flashed. */
export function reveal(el: HTMLElement) {
  // a tab showing one window: another one gets a tab too, when you asked for it (a click)
  if (only && el.dataset.id !== only) return void (navigator.userActivation?.isActive && openInOwnTab(el));
  uncover(el);
  expand(el);
  const card = inside(el) ? recordOf.get(el)!.card : undefined;
  if (card) {
    showTab(card, el);
    uncover(card);
    expand(card);
  }
  const target = card ?? el;
  if (onCanvas(target)) {
    bringToFront(target);
    centerOn(target);
  } else target.scrollIntoView({ block: 'nearest' }); // pinned to the sidebar, or floating: already on screen
  ping(el);
  target.dispatchEvent(new Event('reveal')); // e.g. a session you've now looked at
  notify(); // (a parked window it brought back)
}

/** items/agent.ts tells the controller about each sub-agent (canvas/ can't import items/). */
export function reportAgent(key: string, report: AgentReport) {
  agents.set(key, report);
  notify();
}
export function forgetAgent(key: string) {
  if (agents.delete(key)) notify();
}
/** Is the agent still working (in front or in the background)? */
export const running = (agent: AgentReport) =>
  agent.state === AgentState.Running || agent.state === AgentState.Background;
/** A card's agents, oldest first, finished ones included. */
export const agentsOf = (card: HTMLElement) => [...agents.values()].filter(agent => agent.card === card);
/** The report for the agent whose window `el` is, if it's one. */
export const agentIn = (el: HTMLElement) => [...agents.values()].find(agent => agent.window === el);

/** A saved window back on the page: pending saved state (canvas/core/windowsload.ts) asks for it here. */
let claimSaved: (card: HTMLElement, el: HTMLElement) => boolean = () => false;
export const onSavedClaim = (fn: typeof claimSaved) => {
  claimSaved = fn;
};

onOwned((card, el) => {
  if (recordOf.has(el) || !listable(el)) return;
  if (claimSaved(card, el)) return;
  enlist(recordFor(card), el);
  // Card Content Inline: a window made now starts as a tab inside its card, not recorded (it follows from the window
  // being made, as a lane spot does). A restore keeps the homes saved, and a replayed transcript's windows (in bulk)
  // stay where they always went: the setting is about what the agent makes from now on. It goes in behind the chat;
  // a kind that waits on you selects its own tab (a plan: items/plan/plan.ts).
  if (!loading() && !bulking() && cardContentOf(card) === CardContent.Inline) moveIn(el);
});
onGone(delist);
// a window inside a card that left it some other way (deleted, pinned, full view) and a card that closed (its windows
// come back onto the canvas, in its lane). Parent and class checks only: no layout reads.
let lastSeen = '';
onChange(viewOnly => {
  if (viewOnly) return;
  // which windows are on the page and where: a removal, its Undo or an agent's window parked changes the views too
  const seen = [...records.values()]
    .map(record => record.windows.map(el => (el.isConnected ? (inside(el) ? 'i' : 'o') : '-')).join(''))
    .join('|');
  if (seen !== lastSeen) notify();
  lastSeen = seen;
  for (const record of [...records.values()]) {
    if (!record.card.isConnected && !parked(record.card)) {
      moveAllOut(record.card);
      if (record.pane) unholder(record.pane); // else the detached pane keeps the whole card alive
      records.delete(record.card);
      continue;
    }
    const shown = record.shown;
    if (shown && !inside(shown) && !shown.classList.contains('full')) showTab(record.card, undefined);
  }
});
document.addEventListener(
  'rename',
  e => {
    if (recordOf.has(e.target as HTMLElement)) notify();
  },
  true,
);
