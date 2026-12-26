// Questions about the drawing, and handles on it: which strokes overlap an area (snapshots, what Claude reads,
// the selection box), drawn objects under the pointer, and moving strokes with the canvas selection.

import { uuid } from '../../lib/dom';
import type { Mover } from '../core/drag';
import type { Rect } from '../core/items';
import { changed, view } from '../core/view';
import { recordStrokesMoved } from './inkactions';
import { along, type Mark, roomTaken } from './inkroom';
import { outlinePoints, SHAPE_NAME } from './shapegeom';
import { FIT, inkPlaced, isFitHost, labelAt, paint, type Stroke, strokes, unitsPerHostPx } from './stroke';
import { textHeight, textWidth } from './textsize';

export type Box = { x: number; y: number; w: number; h: number };
/** A stroke's bounding box (x0, y0, x1, y1), measured once after it changes. */
function bbox(s: Stroke) {
  if (s.bb) return s.bb;
  if (s.t != null && !s.sh) {
    const [at, y] = s.p[0],
      width = textWidth(s.t, s.s, s.hand),
      x = s.mid ? at - width / 2 : at;
    return (s.bb = [x, y, x + width, y + textHeight(s.t, s.s)]);
  }
  const xs = s.p.map(q => q[0]),
    ys = s.p.map(q => q[1]),
    m = s.s;
  return (s.bb = [Math.min(...xs) - m, Math.min(...ys) - m, Math.max(...xs) + m, Math.max(...ys) + m]);
}
/** Does a canvas-level stroke overlap `r`? Its box first; then a point really inside (a long diagonal line's box
 *  covers far more than the line). */
const over = (s: Stroke, r: Box) => {
  const [x0, y0, x1, y1] = bbox(s);
  if (x1 < r.x || x0 > r.x + r.w || y1 < r.y || y0 > r.y + r.h) return false;
  return s.t != null || !!s.sh || s.p.some(([x, y]) => x >= r.x && x <= r.x + r.w && y >= r.y && y <= r.y + r.h);
};

/** Canvas-level strokes overlapping a world-space rectangle, as SVG path data + color (for snapshots). */
export function strokesIn(r: Box) {
  return strokes
    .filter(s => !s.host && over(s, r))
    .map(s => {
      const line = s.el?.querySelector('.ink-line') ?? s.el; // a shape's or a filled pen stroke's outline
      const label = s.el?.querySelector('.ink-label');
      return {
        d: line?.getAttribute('d') ?? '',
        area: s.el?.querySelector('.ink-fill')?.getAttribute('d') ?? '',
        color: s.el ? getComputedStyle(s.el).fill : '#000',
        text: s.t,
        solid: s.solid,
        hand: s.hand,
        textColor: label ? getComputedStyle(label).fill : undefined, // on a solid fill: not the stroke's color
        ...(s.sh && s.t
          ? { at: labelAt(s), size: s.fs!, centered: true }
          : { at: s.p[0], size: s.s, centered: !!s.mid }),
      };
    });
}
/** Did you draw anything on or over this window (canvas_list's drawnOn; not what an agent drew)? Cheaper than
 *  strokesIn: stops at the first. */
export const hasInkOver = (el: HTMLElement, r: Box) =>
  strokes.some(s => !s.by && (s.host ? el.contains(s.host) : over(s, r)));

/** The shapes `by` drew (a card's agent; undefined: you) on a window or over its area, for Claude to read as text:
 *  kind, and where. */
export function shapesOn(el: HTMLElement, r: Box, by?: string) {
  return strokes
    .filter(s => s.sh && s.by === by && (s.host ? el.contains(s.host) : over(s, r)))
    .map(s => {
      const [x0, y0, x1, y1] = bbox(s),
        pct = (v: number, a: number, len: number) => Math.round(((v - a) / len) * 100);
      const name = (s.sh === 'ellipse' ? 'an ' : 'a ') + SHAPE_NAME[s.sh!] + (s.f ? ' (filled)' : '');
      if (s.k) return `${name} over the message "${s.k}"`;
      if (s.host) {
        // host units: FIT across for pictures and diagrams, pixels otherwise
        const w = isFitHost(s.host) ? FIT : s.host.offsetWidth,
          h = isFitHost(s.host) ? (FIT * s.host.offsetHeight) / s.host.offsetWidth : s.host.offsetHeight;
        return `${name} at ${pct(x0, 0, w)}–${pct(x1, 0, w)}% across, ${pct(y0, 0, h)}–${pct(y1, 0, h)}% down`;
      }
      return `${name} at ${pct(x0, r.x, r.w)}–${pct(x1, r.x, r.w)}% across, ${pct(y0, r.y, r.h)}–${pct(y1, r.y, r.h)}% down this window`;
    });
}

/** What `by` wrote (a card's agent; undefined: you, with the Text tool) on a window or over its area, for Claude to
 *  read as text. */
export function textsOn(el: HTMLElement, r: Box, by?: string) {
  return strokes.filter(s => s.t && s.by === by && (s.host ? el.contains(s.host) : over(s, r))).map(s => s.t!);
}

/* ---------- for moving drawn objects (canvas/ink/shapes.ts) ---------- */
/** The drawn object this element belongs to: a shape, Text-tool text, or a pen stroke on the canvas itself (pen
 *  strokes on a window stay click-through, so they can't take clicks meant for what's under them). */
export const objectAt = (t: Element) =>
  strokes.find(s => (s.sh || s.t != null || !s.host) && s.el && (s.el === t || s.el.contains(t))) ?? null;
/** Stored units per screen pixel for this stroke's host (the canvas, a window, or a picture scaled to fit). */
export function unitsPerPx(s: Stroke) {
  if (!s.host) return 1 / view.k;
  const k = s.host.getBoundingClientRect().width / s.host.offsetWidth;
  return unitsPerHostPx(s.host) / k;
}

/* ---------- for the canvas selection (canvas/core/select.ts): drawings on the canvas itself ---------- */
/** Canvas-level strokes, shapes and text overlapping a world-space box (all of them without one); `from`: only
 *  among these (a selection box takes the list once, then narrows it each frame). */
export const canvasStrokes = (r?: Box, from = strokes) =>
  from.filter(s => !s.host && s.el && !s.el.dataset.hiddenIn && (!r || over(s, r))); // (not in a collapsed group)
/** Its box in canvas units: x, y, w, h. */
export const strokeRect = (s: Stroke): Box => {
  const [x0, y0, x1, y1] = bbox(s);
  return { x: x0, y: y0, w: x1 - x0, h: y1 - y0 };
};
/** Each stroke's line as small rects, kept until the stroke changes (its measured box is a new one then). */
const lines = new WeakMap<object, Rect[]>();
function lineOf(s: Stroke) {
  const key = bbox(s);
  let line = lines.get(key);
  if (!line) {
    line = along(s.sh && s.sh !== 'line' ? outlinePoints(s.sh, s.p[0], s.p[1], 32) : s.p);
    lines.set(key, line);
  }
  return line;
}
function markOf(s: Stroke): Mark {
  const mark: Mark = { box: strokeRect(s), group: s.g };
  if (s.f || (s.t != null && !s.sh)) return mark; // filled, or text: all of its box
  mark.line = () => lineOf(s);
  mark.outline = !!s.sh && s.sh !== 'line';
  if (s.sh && s.t) {
    const [middle, y] = labelAt(s),
      w = textWidth(s.t, s.fs!, s.hand);
    mark.label = { x: middle - w / 2, y, w, h: textHeight(s.t, s.fs!) };
  }
  return mark;
}
/** The room drawings take on the canvas when a free spot is looked for (inkroom.ts `roomTaken`). */
export const inkRoom = (source: Rect | null, spot?: Rect, under?: Rect[], from = canvasStrokes()) =>
  roomTaken(from.map(markOf), source, spot, under);
/** Mark a stroke as selected or not. */
export const markStroke = (s: Stroke, on: boolean) => {
  s.sel = on;
  s.el?.classList.toggle('ink-sel', on);
};
/** A mover for these strokes, given the total offset from where they are now in canvas units (a stroke on a window
 *  converts it to its window's units). While moving it only shifts their elements (a transform: no re-tracing of
 *  hundreds of pen outlines per frame); `end()` writes the new points and repaints once. `record`: the move is an
 *  action undo can take back (canvas/ink/inkactions.ts; off when nobody moved them: a group settling, an action being
 *  applied). */
export function strokeMover(list: Stroke[], record = true): Mover {
  const f = list.map(s => view.k * unitsPerPx(s)),
    base = list.map(s => s.el?.getAttribute('transform') ?? '');
  let dx = 0,
    dy = 0;
  /** Shift the strokes by an offset from where they started, by transform only (end() writes their points). */
  const move = (x: number, y: number) => {
    dx = x;
    dy = y;
    list.forEach((s, i) => {
      s.el?.setAttribute('transform', `${base[i]} translate(${x * f[i]} ${y * f[i]})`.trim());
      s.dx = x;
      s.dy = y;
    });
    changed(); // arrows on them follow (they read dx/dy: the points only change at the end)
  };
  return Object.assign(move, {
    end: () => {
      const moved = !!(dx || dy);
      list.forEach((s, i) => {
        delete s.dx;
        delete s.dy;
        if (base[i]) s.el?.setAttribute('transform', base[i]);
        else s.el?.removeAttribute('transform');
        if (!moved) return;
        s.p = s.p.map(([x, y, ...r]) => [x + dx * f[i], y + dy * f[i], ...r]);
        paint(s);
      });
      if (moved && record) recordStrokesMoved(list, dx, dy);
      if (moved) inkPlaced(list);
    },
  });
}

/** A drawing and the others in its frameless group (Excalidraw's grouping: they're selected, moved and deleted as
 *  one). ponytail: one level; a group inside a group would need a list of ids per stroke, like Excalidraw's groupIds. */
export const siblings = (s: Stroke) => (s.g ? strokes.filter(o => o.g === s.g) : [s]);
/** Group these drawings without a frame (they leave any frameless group they were in). */
export function groupStrokes(list: Stroke[]) {
  const id = uuid();
  for (const s of list) s.g = id;
  changed();
}
/** Take strokes out of their frameless group. */
export function ungroupStrokes(list: Stroke[]) {
  for (const s of list) delete s.g;
  changed();
}
/** Are these all one frameless group already? */
export const oneGroup = (list: Stroke[]) =>
  !!list[0]?.g && list.every(s => s.g === list[0].g) && siblings(list[0]).length === list.length;

/** Drawings that move along with an item. Each function answers for one item: canvas/core/select.ts (the selection's
 *  drawings, for a selected item), items/group/group.ts (a group's drawings). */
const inkFns: ((el: HTMLElement) => Stroke[])[] = [];
/** Register which drawings move along when an item is dragged: `f(el)` returns them. */
export const inkWith = (f: (el: HTMLElement) => Stroke[]) => {
  inkFns.push(f);
};
/** The drawings that move with these items, each once. */
export const inkOf = (els: HTMLElement[]) => [...new Set(els.flatMap(el => inkFns.flatMap(f => f(el))))];
