// The guided tour: a ring around one part of the page at a time and a card saying what it's for, with Back and Next.
// It starts by itself on a first launch in this browser (main.ts asks `tourDue()`), and again from Settings › Help
// or Ctrl+K. Desktop only: a mouse or trackpad and a window wide enough for the desktop layout (its keys, hover
// tooltips and minimap are what it teaches); elsewhere it never starts and its Settings row and command are left out. Nothing under it is blocked: the ring and its shade let presses through, so each part can be tried while
// it's shown. The steps are lib/tourSteps.ts.
import { $, button, iconButton, keepOnScreen, LUCIDE, make } from './dom';
import { showHelp, tipText } from './help';
import { command } from './keys';
import { setSettingsOpen } from './settings';
import { TOUR_STEPS } from './tourSteps';

const SEEN_KEY = 'drawa:tour-seen', // per browser, like the launch tips: global, the page is the same in every project
  PAD = 6, // the ring's space around its target
  GAP = 12; // between the ring and the card

/** The tour's card: what it says and its buttons. */
interface TourCard {
  card: HTMLElement;
  title: HTMLElement;
  text: HTMLElement;
  count: HTMLElement; // "3 of 11"
  backButton: HTMLButtonElement;
  nextButton: HTMLButtonElement; // Done on the last step
}
interface Open extends TourCard {
  index: number;
  ring: HTMLElement; // the outline round the target; its spread shadow shades the rest of the page
  frame: number; // the requestAnimationFrame that keeps both on the target
  placed: string; // where they were last put, so a frame that changed nothing writes nothing
  back: Element | null; // what had focus before, given it back at the end
}
let open: Open | null = null;
// Draw mode, read from the page (lib/ can't import the canvas): its Esc stops drawing before the tour's ends the tour
const drawingOn = () => document.body.classList.contains('drawing');

// the same conditions hide its row in Settings (help.css): keep them in step
const POINTER = '(hover: hover) and (pointer: fine)',
  desktop = matchMedia(`${POINTER} and (min-width: 761px)`);

/** Should the tour start by itself: on a desktop, never taken or skipped in this browser. */
export const tourDue = () => {
  try {
    return desktop.matches && !localStorage.getItem(SEEN_KEY);
  } catch {
    return false; // storage blocked: it would start on every launch
  }
};
/** Remember the tour was taken (or skipped). */
const markSeen = () => {
  try {
    localStorage.setItem(SEEN_KEY, '1');
  } catch {
    /* private mode: it may start again next launch */
  }
};

/** Is this element on screen at all (a phone layout hides some buttons; a card can be panned away)? */
function onScreen(el: Element) {
  const box = el.getBoundingClientRect();
  return (
    box.width > 0 &&
    box.height > 0 &&
    box.right > 0 &&
    box.bottom > 0 &&
    box.left < innerWidth &&
    box.top < innerHeight &&
    el.checkVisibility()
  );
}
/** The step's target: the first of its selectors that's on screen. */
const targetOf = (selectors: string[]) =>
  selectors.map(selector => document.querySelector(selector)).find(el => el && onScreen(el)) ?? null;

/** Put the ring round the step's target and the card beside it: below, else above, else to a side, else at the
 *  bottom of the page (a target taller than the screen). No target: the ring shrinks to the middle and only shades. */
function place(tour: Open) {
  const target = targetOf(TOUR_STEPS[tour.index].targets),
    box = target?.getBoundingClientRect(),
    where = box ? `${box.left},${box.top},${box.width},${box.height}` : '',
    placed = `${tour.index}:${where}:${innerWidth}x${innerHeight}`;
  if (placed === tour.placed) return;
  tour.placed = placed;
  const { ring, card } = tour;
  ring.classList.toggle('none', !box);
  if (!box) {
    Object.assign(ring.style, { left: `${innerWidth / 2}px`, top: `${innerHeight / 2}px`, width: '0', height: '0' });
    keepOnScreen(card, (innerWidth - card.offsetWidth) / 2, (innerHeight - card.offsetHeight) / 2);
    return;
  }
  const left = box.left - PAD,
    top = box.top - PAD,
    right = box.right + PAD,
    bottom = box.bottom + PAD;
  Object.assign(ring.style, {
    left: `${left}px`,
    top: `${top}px`,
    width: `${right - left}px`,
    height: `${bottom - top}px`,
  });
  const cardWidth = card.offsetWidth,
    cardHeight = card.offsetHeight,
    centerX = box.left + box.width / 2 - cardWidth / 2,
    centerY = box.top + box.height / 2 - cardHeight / 2;
  if (bottom + GAP + cardHeight <= innerHeight - 8) keepOnScreen(card, centerX, bottom + GAP);
  else if (top - GAP - cardHeight >= 8) keepOnScreen(card, centerX, top - GAP - cardHeight);
  else if (right + GAP + cardWidth <= innerWidth - 8) keepOnScreen(card, right + GAP, centerY);
  else if (left - GAP - cardWidth >= 8) keepOnScreen(card, left - GAP - cardWidth, centerY);
  else keepOnScreen(card, centerX, innerHeight);
}

/** Show step `index`: its words, where it is in the tour, and the ring on its part of the page. */
function show(tour: Open, index: number) {
  tour.index = index;
  const step = TOUR_STEPS[index];
  tour.card.setAttribute('aria-label', `Tour: ${step.title}`);
  tour.title.textContent = step.title;
  tour.text.replaceChildren();
  tipText(tour.text, step.text);
  tour.count.textContent = `${index + 1} of ${TOUR_STEPS.length}`;
  tour.backButton.disabled = index === 0;
  tour.nextButton.textContent = index === TOUR_STEPS.length - 1 ? 'Done' : 'Next';
  tour.placed = '';
  place(tour);
  // the card has focus, not Next: Space on a button presses it, and the tour teaches holding Space to pan
  tour.card.focus({ preventScroll: true });
}

/** Step forward or back; past the last step the tour ends. */
function step(by: number) {
  if (!open) return;
  const to = open.index + by;
  if (to >= TOUR_STEPS.length) return endTour();
  if (to >= 0) show(open, to);
}

/** End the tour wherever it is (done or skipped: either way it won't start by itself again). */
export function endTour() {
  if (!open) return;
  const { ring, card, frame, back } = open;
  open = null;
  cancelAnimationFrame(frame);
  ring.remove();
  card.remove();
  markSeen();
  if (back instanceof HTMLElement && back.isConnected) back.focus({ preventScroll: true });
}

/** Build the tour's card (empty: `show` fills it in). */
function makeCard(): TourCard {
  const card = make('div', 'tour float'),
    title = make('h2', 'tour-title'),
    text = make('p', 'tour-text'),
    count = make('span', 'tour-count'),
    backButton = button('Back', '', () => step(-1)),
    nextButton = button('Next', 'primary', () => step(1));
  card.setAttribute('role', 'dialog');
  card.tabIndex = -1;
  const head = make('div', 'tour-head'),
    foot = make('div', 'tour-foot');
  head.append(title, iconButton(LUCIDE.x, 'End the tour (Esc)', endTour));
  foot.append(count, backButton, nextButton);
  card.append(head, text, foot);
  // its own keys while it has focus: the arrows and Enter step (before the selection's nudges see them), Esc ends it
  // unless Draw mode is on (its Esc stops drawing first, as the Draw step says)
  card.onkeydown = e => {
    const by = { ArrowRight: 1, ArrowLeft: -1, ...(e.target === card && { Enter: 1 }) }[e.key];
    if (e.key === 'Escape' && !drawingOn()) endTour();
    else if (by && !e.altKey && !e.ctrlKey && !e.metaKey && !e.shiftKey) step(by);
    else return;
    e.preventDefault();
  };
  return { card, title, text, count, backButton, nextButton };
}

/** Start the tour from its first step (or go back to it, if it's already showing). */
export function startTour() {
  if (!desktop.matches) return;
  if (open) return show(open, 0);
  setSettingsOpen(false); // its Help tab starts it: the panel would cover the toolbar the tour points at
  const ring = make('div', 'tour-ring'),
    parts = makeCard();
  ring.setAttribute('aria-hidden', 'true');
  document.body.append(ring, parts.card);
  const tour: Open = { ...parts, index: 0, ring, frame: 0, placed: '', back: document.activeElement };
  open = tour;
  // ponytail: one rect read a frame while the tour is open, so the ring follows a card being panned or a toolbar
  // that reflows; a ResizeObserver plus the view's onChange would avoid it, but lib/ can't hear the canvas
  const follow = () => {
    if (open !== tour) return;
    place(tour);
    tour.frame = requestAnimationFrame(follow);
  };
  show(tour, 0);
  tour.frame = requestAnimationFrame(follow);
}

// a pointer doesn't change while the page is open, so a phone or tablet never lists it; a desktop window narrowed
// below the layout still does, and starting it there does nothing
if (matchMedia(POINTER).matches) command({ label: 'Take the tour', group: 'Canvas', run: startTour });
// Esc ends it from anywhere, not only while its card has focus (after a click on the part it shows, say). This
// registers before Draw mode's Esc (main.ts imports lib/tour first), so it steps aside while drawing
command({ label: 'End the tour', group: 'Canvas', keys: ['Escape'], when: () => !!open && !drawingOn(), key: endTour });

// Settings › Help: take the tour again, and the shortcut sheet
$('#tour-start').onclick = startTour;
$('#help-keys').onclick = () => {
  setSettingsOpen(false);
  showHelp();
};
