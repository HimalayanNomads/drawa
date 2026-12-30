// Your prompts as landmarks in a card's log: the current turn's prompt stays pinned over the top while its answer
// scrolls (watchTurns), clicking the pin goes back to where that turn starts, and Alt+Up / Alt+Down step between them.
import { LUCIDE, make, reducedMotion, typing } from '../../lib/dom';
import { command, MOD } from '../../lib/keys';
import type { Session } from '../../types/session';
import { cards, cur } from './session';

/** A bubble for a message you sent. The text sits in its own element, so it reads apart from the bubble's chips and
 *  buttons (bubbleText, the pin). */
export function promptBubble(text: string, classes = '') {
  const box = make('div', `me ${classes}`.trim());
  box.append(make('span', 'said', text));
  return box;
}
/** What a bubble says, '' when it says nothing typed (pictures alone). */
export const bubbleText = (box: Element) => box.querySelector(':scope > .said')?.textContent ?? '';

// a smooth scroll still under way: the next press steps on from where it's going, not from where it is mid-glide
const going = new WeakMap<HTMLElement, { top: number; at: number }>();
const GLIDE_MS = 500;
function scrollLog(log: HTMLElement, top: number) {
  going.set(log, { top, at: performance.now() });
  log.scrollTo({ top, behavior: reducedMotion() ? 'auto' : 'smooth' });
}

/** Pin the current turn's prompt over the top of a card's log, and return the pin to put just before the log. */
// The pin is a bar outside the log (a zero-height row its bar hangs down from), not a sticky bubble: the bubbles keep
// their full height in the flow, so scroll anchoring has nothing to fight, and nothing that walks the log's entries
// (replay, "Show earlier", clearing, content-visibility) ever meets it. It shows the newest prompt whose top is above
// the log's, while no prompt from that one on is in view. Two observers, no layout reads: `above` has its root
// stretched far down, so a bubble that leaves the top edge always reports it, even when a jump skips past the view;
// `inView` is the plain view. Bubbles are found by watching the log's own children, so a replayed transcript lands as
// one batch of records and clearing the log stops watching what it took away.
export function watchTurns(log: HTMLElement) {
  const bar = make('button', 'turnbar'),
    pin = make('div', 'turnpin');
  bar.type = 'button';
  pin.append(bar);
  pin.hidden = true;
  const isAbove = new Set<Element>(),
    isInView = new Set<Element>();
  let shown: HTMLElement | undefined;
  /** Show the newest prompt above the top, unless it or a newer one is in view. */
  const update = () => {
    const boxes = [...log.querySelectorAll<HTMLElement>(':scope > .me')],
      at = boxes.findLastIndex(box => isAbove.has(box)),
      current = at >= 0 && !boxes.slice(at).some(box => isInView.has(box)) ? boxes[at] : undefined;
    pin.hidden = !current;
    if (!current || current === shown) return;
    shown = current;
    const text = bubbleText(current).trim() || 'Pictures you sent',
      arrow = make('span', 'up');
    arrow.innerHTML = LUCIDE.arrowUp;
    bar.replaceChildren(make('span', 'said', text), arrow);
    bar.title = `${text}\n\nClick to go back to the start of this turn`;
  };
  const mark =
    (into: Set<Element>, test: (entry: IntersectionObserverEntry) => boolean) =>
    (entries: IntersectionObserverEntry[]) => {
      for (const entry of entries) {
        if (test(entry)) into.add(entry.target);
        else into.delete(entry.target);
      }
      update();
    };
  const above = new IntersectionObserver(
    mark(isAbove, entry => !!entry.rootBounds && entry.boundingClientRect.top < entry.rootBounds.top - 1),
    { root: log, rootMargin: '0px 0px 1000000px 0px', threshold: 1 },
  );
  const inView = new IntersectionObserver(
    mark(isInView, entry => entry.isIntersecting),
    { root: log },
  );
  const isBubble = (node: Node): node is HTMLElement => node instanceof HTMLElement && node.classList.contains('me');
  const children = new MutationObserver(records => {
    for (const record of records) {
      record.addedNodes.forEach(node => {
        if (isBubble(node)) [above, inView].forEach(observer => observer.observe(node));
      });
      record.removedNodes.forEach(node => {
        if (!isBubble(node)) return;
        [above, inView].forEach(observer => observer.unobserve(node));
        isAbove.delete(node);
        isInView.delete(node);
      });
    }
    update();
  });
  children.observe(log, { childList: true });
  bar.onclick = () => shown?.isConnected && scrollLog(log, shown.offsetTop);
  unwatchers.set(log, () => {
    children.disconnect();
    above.disconnect();
    inView.disconnect();
  });
  return pin;
}
const unwatchers = new WeakMap<HTMLElement, () => void>();
/** Stop watching a log (its card closed). */
export function unwatchTurns(log: HTMLElement) {
  unwatchers.get(log)?.();
  unwatchers.delete(log);
}

/** Alt+Up / Alt+Down: to the previous or next prompt in the card's log. Up from inside a turn goes to its own start
 *  first, as clicking the pinned prompt does. */
function step(S: Session, dir: 1 | -1) {
  const log = S.log,
    boxes = [...log.querySelectorAll<HTMLElement>(':scope > .me')];
  if (!boxes.length) return;
  const pending = going.get(log),
    from = pending && performance.now() - pending.at < GLIDE_MS ? pending.top : log.scrollTop,
    tops = boxes.map(box => box.offsetTop); // one layout, then plain reads: nothing is written in between
  const top = dir < 0 ? tops.findLast(t => t < from - 1) : tops.find(t => t > from + 1);
  if (top !== undefined) scrollLog(log, top);
}

/** The card the keys act on: the one the key was pressed in, else the focused one. */
const cardOf = (e: KeyboardEvent) =>
  (e.target instanceof Element && cards.find(S => S.card.contains(e.target as Element))) || cur;
// They work in the message box too (Alt+arrows edit nothing there), but not in other fields, and not on a Mac,
// where Option+Up/Down moves the caret to a paragraph's start or end
const allowed = (e: KeyboardEvent) =>
  !typing(e.target) || (MOD !== '⌘' && e.target instanceof HTMLTextAreaElement && !!e.target.closest('.card .compose'));
/** Run a step in the key's card, passing the key on when there's none. */
const stepKey = (dir: 1 | -1) => (e: KeyboardEvent) => {
  const S = cardOf(e);
  if (!S) return false;
  step(S, dir);
};
command({
  label: 'Previous prompt in the session',
  group: 'Windows',
  alone: true,
  keys: ['Alt+ArrowUp'],
  anywhere: true,
  when: allowed,
  key: stepKey(-1),
  tip: '`Alt+↑` and `Alt+↓` step between your prompts in a session; clicking the pinned prompt goes back to its start',
});
command({
  label: 'Next prompt in the session',
  group: 'Windows',
  alone: true,
  keys: ['Alt+ArrowDown'],
  anywhere: true,
  when: allowed,
  key: stepKey(1),
});
