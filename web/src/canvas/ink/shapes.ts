// Shapes in Draw mode (rectangle, ellipse, diamond, line) and moving your drawn objects around. A shape is an ink
// stroke (canvas/ink/stroke.ts) whose two points are its corners, or a line's two ends: it attaches to windows, scales in
// full view, follows chat rows, saves, erases and undoes like any stroke. In Select mode (not drawing), a shape or a
// piece of Text-tool text is an object in the canvas selection (canvas/core/select.ts): click to select it (Shift adds
// it), drag to move the selection, drag a corner to resize a lone shape; Delete, Esc and the arrow keys are the
// selection's own.

import { make, perFrame } from '../../lib/dom';
import { track } from '../core/drag';
import { handDrag } from '../core/mode';
import { inkSelected, onSelect, selected, selectedInk, selectInk, selectionMover } from '../core/select';
import { changed, onChange, view } from '../core/view';
import { drawing } from './ink';
import { startStrokeChange } from './inkactions';
import { objectAt, unitsPerPx } from './inksel';
import { labelShape } from './inktext';
import { paint, type Stroke, strokes } from './stroke';

/* ---------- Select mode: a lone selected shape gets a frame and corner handles to resize it ---------- */
const box = document.body.appendChild(make('div', 'shape-sel'));
box.hidden = true;
const handles = [0, 1, 2, 3].map(i => {
  const h = box.appendChild(make('i', 'h'));
  h.dataset.c = String(i);
  return h;
}); // corners: tl tr br bl
let picked: Stroke | null = null;

// the frame follows the selection: exactly one drawing and no windows
onSelect(() => {
  const ink = selectedInk();
  picked = ink.length === 1 && !selected().length ? ink[0] : null;
  place();
});
/** Frame the picked object on screen; shapes get corner handles (a line only at its two ends). */
function place() {
  const el = picked?.el;
  if (!picked || !el?.isConnected || drawing) {
    box.hidden = true;
    if (picked && !el?.isConnected) picked = null;
    return;
  }
  const r = el.getBoundingClientRect();
  Object.assign(box.style, { left: `${r.left}px`, top: `${r.top}px`, width: `${r.width}px`, height: `${r.height}px` });
  box.hidden = false;
  const [a, b] = picked.p;
  handles.forEach((h, i) => {
    const cx = i === 1 || i === 2 ? 1 : 0,
      cy = i >= 2 ? 1 : 0;
    /** Is point `q` on this corner's side of `o` on both axes? */
    // a line has a point at this corner only if one end is extreme on both axes here
    const at = (q: number[], o: number[]) => (cx ? q[0] >= o[0] : q[0] <= o[0]) && (cy ? q[1] >= o[1] : q[1] <= o[1]);
    h.hidden = !picked!.sh || (picked!.sh === 'line' && !at(a, b) && !at(b, a));
  });
}
/* ---------- hover: a light frame on the drawn object under the pointer, so a thin stroke shows it's there ---------- */
const hoverFrame = document.body.appendChild(make('div', 'ink-hover'));
hoverFrame.hidden = true;
let hovered: Stroke | null = null;
document.addEventListener('pointerover', event => {
  const stroke = objectAt(event.target as Element);
  if (stroke === hovered) return;
  hovered = stroke;
  frameHovered();
});
/** Frame the hovered object; not while drawing, dragging or panning, nor when it already has the selection's frame. */
function frameHovered() {
  const el = hovered?.el;
  if (!hovered || !el?.isConnected || hovered.sel || drawing || handDrag() || document.body.dataset.inkDrag) {
    hoverFrame.hidden = true;
    return;
  }
  const r = el.getBoundingClientRect();
  Object.assign(hoverFrame.style, {
    left: `${r.left}px`,
    top: `${r.top}px`,
    width: `${r.width}px`,
    height: `${r.height}px`,
  });
  hoverFrame.hidden = false;
}
onSelect(frameHovered);
/** Keep both frames on their objects as the canvas pans, zooms or scrolls. */
const follow = () => {
  place();
  frameHovered();
};
onChange(follow);
addEventListener('scroll', perFrame(follow), { capture: true, passive: true }); // a streaming chat scrolls often

/** Hold one cursor while a drawn object is dragged or resized: under a moving pointer a thin stroke slips away, and the
 *  cursor would flicker back to the canvas's. Returns what lets it go. */
function holdCursor(cursor: string) {
  document.body.dataset.inkDrag = cursor;
  document.body.style.setProperty('--ink-drag', cursor);
  frameHovered();
  return () => {
    delete document.body.dataset.inkDrag;
    document.body.style.removeProperty('--ink-drag');
    frameHovered();
  };
}

// pressing a drawn object (before the canvas pans or boxes a selection, and before windows drag)
document.addEventListener(
  'pointerdown',
  e => {
    const t = e.target as Element;
    if (e.button !== 0 || drawing) return;
    const corner = t.closest<HTMLElement>('.shape-sel .h');
    if (corner && picked?.sh) {
      // resize: move whichever point is extreme on this corner's sides
      const i = Number(corner.dataset.c),
        cx = i === 1 || i === 2,
        cy = i >= 2,
        s = picked,
        orig = s.p.map(q => [...q]),
        k = unitsPerPx(s);
      const ix = orig[0][0] <= orig[1][0] === !cx ? 0 : 1,
        iy = orig[0][1] <= orig[1][1] === !cy ? 0 : 1;
      const done = startStrokeChange([s]);
      const letGo = holdCursor(getComputedStyle(corner).cursor);
      track(
        corner,
        e,
        (dx, dy) => {
          s.p[ix][0] = orig[ix][0] + dx * k;
          s.p[iy][1] = orig[iy][1] + dy * k;
          paint(s);
          place();
          changed(); /* its arrows follow */
        },
        () => {
          letGo();
          if (s.p.some((q, j) => q[0] !== orig[j][0] || q[1] !== orig[j][1])) done();
          changed();
        },
      );
      return;
    }
    const s = handDrag() ? null : objectAt(t);
    if (!s) return;
    if (!inkSelected(s)) selectInk(s, e.shiftKey);
    const move = selectionMover(); // the whole selection moves, windows too; screen px to canvas units
    const letGo = holdCursor('grabbing');
    track(
      t,
      e,
      (dx, dy) => {
        move(dx / view.k, dy / view.k);
        place();
      },
      () => {
        letGo();
        move.end();
        place();
      },
    );
  },
  true,
);

/* ---------- double-click a shape to label it ---------- */
/** The shape a double-click is on: its outline, or anywhere inside it with nothing else in the way (empty canvas for
 *  one on the canvas, its window for one drawn on a window). The smallest wins when shapes nest. Lines take no label.
 *  ponytail: shapes in a frameless group are left to the group's own double-click (into the group); label them before
 *  grouping, or ungroup. */
function shapeAt(event: MouseEvent) {
  const target = event.target as Element;
  const emptyCanvas = target.matches('#stage, #world, #edges, #inkworld');
  let best: Stroke | null = null,
    bestArea = Infinity;
  for (const shape of strokes) {
    if (!shape.sh || shape.sh === 'line' || shape.g || !shape.el?.isConnected || shape.el.dataset.hiddenIn) continue;
    const reachable = shape.el.contains(target) || (shape.host ? shape.host.contains(target) : emptyCanvas);
    if (!reachable) continue;
    const box = shape.el.getBoundingClientRect(); // one double-click, not a frame: fine to measure each
    const inside =
      event.clientX >= box.left &&
      event.clientX <= box.right &&
      event.clientY >= box.top &&
      event.clientY <= box.bottom;
    if (inside && box.width * box.height < bestArea) {
      best = shape;
      bestArea = box.width * box.height;
    }
  }
  return best;
}
document.addEventListener(
  'dblclick',
  event => {
    if (drawing || handDrag()) return;
    const shape = shapeAt(event);
    if (!shape) return;
    event.stopPropagation(); // not a new note on the canvas, nor the window's own double-click
    event.preventDefault();
    labelShape(shape);
  },
  true,
);
