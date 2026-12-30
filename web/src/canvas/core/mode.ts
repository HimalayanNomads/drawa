// The canvas's two pointer modes, like Excalidraw: Select (drag on empty canvas draws a selection box) and Hand
// (drag pans). Holding Space is a temporary hand. Middle button and wheel always pan, whichever mode.
import { $, pressed, shortcutOk } from '../../lib/dom';
import { persist, saveSoon } from '../../lib/store';
import { stage } from './view';

export type Mode = 'select' | 'hand';
// phones and tablets without a mouse: one finger has to pan
const touchOnly = matchMedia('(pointer: coarse)').matches && !matchMedia('(any-pointer: fine)').matches;
let mode: Mode = touchOnly ? 'hand' : 'select';
let saved: Mode | undefined; // the computer's mode, in the same layout: a phone neither takes it nor changes it
let space = false;
const buttons = { select: $('#mode-select'), hand: $('#mode-hand') };

/** Does a drag on empty canvas pan right now? */
export const handDrag = () => mode === 'hand' || space;

/** Bring the stage's cursor and the mode buttons in line with the mode. */
export function syncMode() {
  stage.classList.toggle('hand', handDrag());
  // Draw mode (body.drawing, canvas/ink/ink.ts) is the tool in use then: Select and Hand don't look picked beside it
  const drawing = document.body.classList.contains('drawing');
  for (const [m, b] of Object.entries(buttons)) pressed(b, m === mode && !drawing);
}
/** Switch between Select and Hand mode (saved with the layout). */
export function setMode(m: Mode) {
  mode = m;
  syncMode();
  saveSoon();
}
persist(
  'mode',
  () => (touchOnly ? saved : mode),
  (m: Mode | undefined) => {
    if (m !== 'select' && m !== 'hand') return;
    if (touchOnly) saved = m;
    else setMode(m);
  },
  0,
);

buttons.select.onclick = () => setMode('select');
buttons.hand.onclick = () => setMode('hand');

addEventListener('keydown', e => {
  if (e.key !== ' ' || !shortcutOk(e) || (e.target as Element).closest?.('button')) return; // Space on a button presses it
  e.preventDefault(); // no page scroll
  if (!space) {
    space = true;
    syncMode();
  }
});
addEventListener('keyup', e => {
  if (e.key === ' ' && space) {
    space = false;
    syncMode();
  }
});
addEventListener('blur', () => {
  if (space) {
    space = false;
    syncMode();
  }
}); // released in another window
syncMode();
