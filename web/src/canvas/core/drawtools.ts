// Claude's drawing tools (canvas_draw, canvas_redraw, canvas_erase): pen strokes, shapes and text on the canvas, made
// as the same strokes Draw mode makes, so they save, select, move, group and undo like yours. An agent changes or
// erases only drawings its own card made (a stroke's `by`), never yours. canvas/core/tools.ts runs them.
import { asOneUndoStep } from '../../lib/actions';
import { uuid } from '../../lib/dom';
import type { Session } from '../../types/session';
import { eraseStrokes, recordStrokesAdded, startStrokeChange } from '../ink/inkactions';
import { type Box, canvasStrokes, siblings, strokeRect } from '../ink/inksel';
import { curveThrough, SHAPE_NAME, SHAPES, type Shape } from '../ink/shapegeom';
import { inkPlaced, paint, type Stroke, strokes } from '../ink/stroke';
import { shortId } from './items';
import { nearestFree, spotBeside } from './placement';
import { changed } from './view';

type Args = Record<string, unknown>;
type Point = [number, number];

/** The toolbar's colors and pen widths, by the names agents use. */
const COLORS: Record<string, string> = { ink: 'ink', teal: 'edit', violet: 'write', amber: 'run', red: 'danger' };
const PEN_WIDTHS: Record<string, number> = { thin: 2, medium: 4, thick: 9 };
const FONT_SIZE = 18;
const MAX_SHAPES = 200; // per call
const MAX_POINTS = 500; // per pen stroke, as sent
const MAX_COORDINATE = 1_000_000;

/** A number argument, checked; `fallback` when it's left out (without one it's required). */
function numberOf(value: unknown, name: string, fallback?: number): number {
  if (value == null && fallback != null) return fallback;
  if (typeof value !== 'number' || !Number.isFinite(value) || Math.abs(value) > MAX_COORDINATE)
    throw new Error(`${name} must be a number.`);
  return value;
}
/** A size argument: a number above zero. */
function lengthOf(value: unknown, name: string, fallback?: number): number {
  const length = numberOf(value, name, fallback);
  if (length <= 0) throw new Error(`${name} must be more than 0.`);
  return length;
}
/** What a name stands for in one of the tables above. */
function choiceOf<Value>(table: Record<string, Value>, value: unknown, name: string, fallback: string): Value {
  const key = String(value ?? fallback);
  if (!Object.hasOwn(table, key)) throw new Error(`${name} must be one of: ${Object.keys(table).join(', ')}.`);
  return table[key];
}
/** A list of [x, y] points, checked. */
function pointsOf(value: unknown, name: string): Point[] {
  if (!Array.isArray(value) || value.length < 2 || value.length > MAX_POINTS)
    throw new Error(`${name} must be a list of 2 to ${MAX_POINTS} [x, y] points.`);
  return value.map(point => {
    if (!Array.isArray(point) || point.length !== 2) throw new Error(`Each of ${name} must be [x, y].`);
    return [numberOf(point[0], name), numberOf(point[1], name)];
  });
}
const isShape = (kind: string): kind is Shape => (SHAPES as string[]).includes(kind);

/** One shape as Claude describes it, as a stroke (not on the canvas yet). */
function strokeFrom(shape: Args, index: number, cid: string): Stroke {
  const name = (field: string) => `shapes[${index}].${field}`;
  if (!shape || typeof shape !== 'object') throw new Error(`shapes[${index}] must be an object.`);
  const kind = String(shape.kind);
  const width = choiceOf(PEN_WIDTHS, shape.size, name('size'), 'medium');
  const text = typeof shape.text === 'string' ? shape.text.trim() : '';
  const base = { c: choiceOf(COLORS, shape.color, name('color'), 'ink'), s: width, sim: false, id: uuid(), by: cid };
  if (kind === 'pen') {
    const points = pointsOf(shape.points, name('points'));
    return { ...base, p: curveThrough(points, width * 1.5, shape.straight === true) };
  }
  if (kind === 'line') {
    const points = pointsOf(shape.points, name('points'));
    if (points.length !== 2) throw new Error(`${name('points')}: a line has exactly two; use pen for more.`);
    return { ...base, sh: 'line', p: points };
  }
  const x = numberOf(shape.x, name('x')),
    y = numberOf(shape.y, name('y'));
  const fontSize = lengthOf(shape.font_size, name('font_size'), FONT_SIZE);
  if (kind === 'text') {
    if (!text) throw new Error(`${name('text')} is required for text.`);
    return { ...base, s: fontSize, p: [[x, y]], t: text };
  }
  if (!isShape(kind)) throw new Error(`${name('kind')} must be one of: pen, text, ${SHAPES.join(', ')}.`);
  const corner: Point = [x + lengthOf(shape.w, name('w')), y + lengthOf(shape.h, name('h'))];
  return {
    ...base,
    sh: kind,
    p: [[x, y], corner],
    ...(shape.fill === true ? { f: true } : {}),
    ...(text ? { t: text, fs: fontSize } : {}),
  };
}

/** The box around several boxes. */
function around(boxes: Box[]): Box {
  const x = Math.min(...boxes.map(box => box.x)),
    y = Math.min(...boxes.map(box => box.y));
  return {
    x,
    y,
    w: Math.max(...boxes.map(box => box.x + box.w)) - x,
    h: Math.max(...boxes.map(box => box.y + box.h)) - y,
  };
}
/** The box around strokes' own points, without the pen's width (text: its corner only). */
const pointsBox = (list: Stroke[]) => around(list.flatMap(stroke => stroke.p.map(([x, y]) => ({ x, y, w: 0, h: 0 }))));
const rounded = (box: Box): Box => ({
  x: Math.round(box.x),
  y: Math.round(box.y),
  w: Math.round(box.w),
  h: Math.round(box.h),
});
/** Shift points by an offset. */
const shift = (stroke: Stroke, offsetX: number, offsetY: number) => {
  stroke.p = stroke.p.map(([x, y]) => [x + offsetX, y + offsetY]);
  stroke.bb = undefined;
};

/** A free spot for a drawing beside the card. Window placement doesn't know about ink, so step below any in the way.
 *  ponytail: gives up after 50 drawings in a row and overlaps; teach nearestFree about strokes if that happens. */
function freeSpot(card: HTMLElement, box: Box): Box {
  let spot: Box = spotBeside(card, box.w, box.h);
  spot = { ...spot, w: box.w, h: box.h }; // spotBeside narrows windows on a phone; a drawing keeps its size
  for (let attempt = 0; attempt < 50; attempt++) {
    const inTheWay = canvasStrokes(spot);
    if (!inTheWay.length) break;
    const taken = around(inTheWay.map(strokeRect));
    spot = nearestFree({ ...spot, y: taken.y + taken.h + 32 });
  }
  return spot;
}

/** canvas_draw: new strokes, one undo step. */
function draw(S: Session, args: Args) {
  if (!Array.isArray(args.shapes) || !args.shapes.length || args.shapes.length > MAX_SHAPES)
    throw new Error(`shapes must be a list of 1 to ${MAX_SHAPES} shapes.`);
  if ((args.x == null) !== (args.y == null)) throw new Error('Pass both x and y, or neither.');
  const list = args.shapes.map((shape, index) => strokeFrom(shape, index, S.cid)); // all checked before any is drawn
  if (args.x != null) {
    const x = numberOf(args.x, 'x'),
      y = numberOf(args.y, 'y');
    for (const stroke of list) shift(stroke, x, y);
  } else {
    const box = around(list.map(strokeRect)),
      spot = freeSpot(S.card, box);
    for (const stroke of list) shift(stroke, spot.x - box.x, spot.y - box.y);
  }
  if (list.length > 1 && args.group !== false) {
    const group = uuid();
    for (const stroke of list) stroke.g = group;
  }
  asOneUndoStep(() => {
    strokes.push(...list);
    list.forEach(paint);
    recordStrokesAdded(...list);
    inkPlaced(list);
  });
  changed();
  return {
    drawn: list.map(stroke => ({ id: shortId(stroke.id!), kind: kindOf(stroke) })),
    box: rounded(around(list.map(strokeRect))),
  };
}
/** What a drawing is called in canvas_list. */
export const kindOf = (stroke: Stroke) => (stroke.sh ? SHAPE_NAME[stroke.sh] : stroke.t != null ? 'text' : 'pen');

/** Where a drawing is, with the ones grouped with it: null when none has this id (a unique prefix is enough). */
export function drawingBox(id: string): Box | null {
  const matches = id ? canvasStrokes().filter(stroke => stroke.id?.startsWith(id)) : [];
  return matches.length === 1 ? around(siblings(matches[0]).map(strokeRect)) : null;
}

/** The drawings these ids name, all made by this card's agent; anything else is refused. */
function ownDrawings(S: Session, ids: unknown): Stroke[] {
  if (!Array.isArray(ids) || !ids.length) throw new Error('ids must be a list of drawing ids from canvas_list.');
  const onCanvas = canvasStrokes();
  const found = ids.map(id => {
    const wanted = String(id).trim();
    const matches = wanted ? onCanvas.filter(stroke => stroke.id?.startsWith(wanted)) : [];
    if (matches.length !== 1)
      throw new Error(
        `${matches.length ? 'More than one drawing matches' : 'No drawing with id'} "${wanted}". Call canvas_list for the current ids.`,
      );
    if (matches[0].by !== S.cid)
      throw new Error(`You didn't draw "${wanted}", so you can't change or erase it. Ask the user to.`);
    if (matches[0].dx != null) throw new Error(`The user is moving "${wanted}" right now. Try again in a moment.`);
    return matches[0];
  });
  return [...new Set(found)];
}

/** canvas_redraw: move, resize, restyle or retype drawings in place, one undo step. */
function redraw(S: Session, args: Args) {
  const list = ownDrawings(S, args.ids);
  const fields = ['x', 'y', 'w', 'h', 'text', 'color', 'size', 'fill'].filter(field => args[field] != null);
  if (!fields.length) throw new Error('Nothing to change: pass x, y, w, h, text, color, size and/or fill.');
  // everything is checked before anything changes
  const from = pointsBox(list);
  if ((args.w != null && !from.w) || (args.h != null && !from.h))
    throw new Error('Text and straight lines have no width or height to change there: move them, or draw them again.');
  const x = numberOf(args.x, 'x', from.x),
    y = numberOf(args.y, 'y', from.y),
    scaleX = args.w != null ? lengthOf(args.w, 'w') / from.w : 1,
    scaleY = args.h != null ? lengthOf(args.h, 'h') / from.h : 1;
  const color = args.color != null ? choiceOf(COLORS, args.color, 'color', 'ink') : null,
    width = args.size != null ? choiceOf(PEN_WIDTHS, args.size, 'size', 'medium') : null;
  const text = args.text != null ? String(args.text).trim() : null;
  if (text != null && (list.length > 1 || (list[0].t == null && (!list[0].sh || list[0].sh === 'line'))))
    throw new Error('text needs one id: a text, or a rectangle, ellipse or diamond to label.');
  if (text === '' && !list[0].sh) throw new Error("text can't be empty. Use canvas_erase to take it off.");
  const done = startStrokeChange(list);
  for (const stroke of list) {
    stroke.p = stroke.p.map(([pointX, pointY]) => [x + (pointX - from.x) * scaleX, y + (pointY - from.y) * scaleY]);
    if (color) stroke.c = color;
    if (width && (stroke.sh || stroke.t == null)) stroke.s = width; // a text's `s` is its font size
    if (typeof args.fill === 'boolean' && stroke.sh && stroke.sh !== 'line') stroke.f = args.fill;
    if (text != null) {
      stroke.t = text || undefined;
      if (stroke.sh) stroke.fs ??= FONT_SIZE;
    }
    paint(stroke);
  }
  asOneUndoStep(() => {
    done();
    inkPlaced(list);
  });
  changed();
  return { redrawn: list.map(stroke => shortId(stroke.id!)), box: rounded(around(list.map(strokeRect))) };
}

/** canvas_erase: take the agent's own drawings off; undo brings them back. */
function erase(S: Session, args: Args) {
  const list = ownDrawings(S, args.ids);
  const erased = list.map(stroke => shortId(stroke.id!));
  eraseStrokes(...list);
  return { erased };
}

/** The drawing tools by name; each returns its answer, or throws with a message the agent sees. */
export const drawTools = new Map<string, (S: Session, args: Args) => object>([
  ['canvas_draw', draw],
  ['canvas_redraw', redraw],
  ['canvas_erase', erase],
]);
