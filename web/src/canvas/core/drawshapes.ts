// What an agent describes in canvas_draw (canvas/core/drawtools.ts), checked and turned into strokes.
import { uuid } from '../../lib/dom';
import { arrowPath, curveThrough, SHAPES, type Shape } from '../ink/shapegeom';
import type { Stroke } from '../ink/stroke';
import { wrapText } from '../ink/textsize';

export type Args = Record<string, unknown>;
type Point = [number, number];

/** The toolbar's colors and pen widths, by the names agents use. */
export const COLORS: Record<string, string> = {
  ink: 'ink',
  teal: 'edit',
  violet: 'write',
  amber: 'run',
  red: 'danger',
  blue: 'blue',
  green: 'green',
  pink: 'pink',
  gray: 'gray',
  paper: 'paper',
};
export const PEN_WIDTHS: Record<string, number> = { thin: 2, medium: 4, thick: 9 };
/** Handwriting, or the interface font. */
export const FONTS: Record<string, boolean> = { plain: false, hand: true };
/** A fill as a stroke holds it: filled or not, and whether it's opaque. */
type Fill = Required<Pick<Stroke, 'f' | 'solid'>>;
const FILLS: Record<string, Fill> = {
  none: { f: false, solid: false },
  light: { f: true, solid: false },
  solid: { f: true, solid: true },
  true: { f: true, solid: false }, // plain yes or no works too
  false: { f: false, solid: false },
};
export const FONT_SIZE = 18;
const MAX_SHAPES = 200; // per call, before repeats
const MAX_STROKES = 1000; // per call, repeats included
const MAX_SAVED_POINTS = 40_000; // per call: every project's layout shares about 5 MB
const MAX_POINTS = 500; // per pen stroke, as sent
const MAX_COORDINATE = 1_000_000;

/** A number argument, checked; `fallback` when it's left out (without one it's required). */
export function numberOf(value: unknown, name: string, fallback?: number): number {
  if (value == null && fallback != null) return fallback;
  if (typeof value !== 'number' || !Number.isFinite(value) || Math.abs(value) > MAX_COORDINATE)
    throw new Error(`${name} must be a number.`);
  return value;
}
/** A size argument: a number above zero. */
export function lengthOf(value: unknown, name: string, fallback?: number): number {
  const length = numberOf(value, name, fallback);
  if (length <= 0) throw new Error(`${name} must be more than 0.`);
  return length;
}
/** What a name stands for in one of the tables above. */
export function choiceOf<Value>(table: Record<string, Value>, value: unknown, name: string, fallback: string): Value {
  const key = String(value ?? fallback);
  if (!Object.hasOwn(table, key)) throw new Error(`${name} must be one of: ${Object.keys(table).join(', ')}.`);
  return table[key];
}
/** A fill argument as a stroke's fields. */
export function fillOf(value: unknown, name: string): Fill {
  const key = String(value ?? 'none');
  if (!Object.hasOwn(FILLS, key)) throw new Error(`${name} must be one of: none, light, solid.`);
  return FILLS[key];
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

/** The room for text inside a shape: narrower in the round and pointed ones. */
export function labelRoom(stroke: Stroke) {
  const [[x0, y0], [x1, y1]] = stroke.p,
    share = stroke.sh === 'ellipse' ? 0.7 : stroke.sh === 'diamond' ? 0.5 : 1;
  return { w: (Math.abs(x1 - x0) - stroke.s) * share - 8, h: (Math.abs(y1 - y0) - stroke.s) * share };
}

/** One shape as Claude describes it, as a stroke (not on the canvas yet). */
function strokeFrom(shape: Args, index: number, cid: string): Stroke {
  const name = (field: string) => `shapes[${index}].${field}`;
  if (!shape || typeof shape !== 'object') throw new Error(`shapes[${index}] must be an object.`);
  const kind = String(shape.kind);
  const width = choiceOf(PEN_WIDTHS, shape.size, name('size'), 'medium');
  const text = typeof shape.text === 'string' ? shape.text.trim() : '';
  const hand = choiceOf(FONTS, shape.font, name('font'), 'plain'),
    fill = fillOf(shape.fill, name('fill'));
  const base = { c: choiceOf(COLORS, shape.color, name('color'), 'ink'), s: width, sim: false, id: uuid(), by: cid };
  if (kind === 'pen' || kind === 'arrow') {
    const path = curveThrough(pointsOf(shape.points, name('points')), width * 1.5, shape.straight === true);
    if (kind === 'pen') return { ...base, p: path, ...(fill.f ? fill : {}) };
    const [start, end] = [path[0], path[path.length - 1]],
      headLength = Math.min(8 + width * 2, Math.max(4, Math.hypot(end[0] - start[0], end[1] - start[1]) / 2));
    return { ...base, p: arrowPath(path, headLength, width, shape.both_ends === true) };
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
    const wrapped = shape.w == null ? text : wrapText(text, fontSize, lengthOf(shape.w, name('w')), hand);
    return { ...base, hand, s: fontSize, p: [[x, y]], t: wrapped };
  }
  if (!isShape(kind)) throw new Error(`${name('kind')} must be one of: pen, arrow, text, ${SHAPES.join(', ')}.`);
  const corner: Point = [x + lengthOf(shape.w, name('w')), y + lengthOf(shape.h, name('h'))];
  const stroke: Stroke = { ...base, sh: kind, p: [[x, y], corner], ...(fill.f ? fill : {}) };
  return text ? { ...stroke, hand, t: wrapText(text, fontSize, labelRoom(stroke).w, hand), fs: fontSize } : stroke;
}

/** How far each copy of a shape is from the first (`repeat`: a grid); just the shape itself without one. */
function copiesOf(shape: Args, index: number): Point[] {
  if (shape.repeat == null) return [[0, 0]];
  const name = (field: string) => `shapes[${index}].repeat.${field}`;
  const grid = shape.repeat as Args;
  const columns = numberOf(grid.columns, name('columns'), 1),
    rows = numberOf(grid.rows, name('rows'), 1);
  if (![columns, rows].every(count => Number.isInteger(count) && count >= 1 && count <= MAX_STROKES))
    throw new Error(`${name('columns')} and rows must be whole numbers from 1 to ${MAX_STROKES}.`);
  if (columns * rows > MAX_STROKES) throw new Error(`shapes[${index}]: at most ${MAX_STROKES} copies.`);
  const stepX = numberOf(grid.dx, name('dx'), columns > 1 ? undefined : 0),
    stepY = numberOf(grid.dy, name('dy'), rows > 1 ? undefined : 0);
  return Array.from({ length: columns * rows }, (_, copy) => [
    (copy % columns) * stepX,
    Math.floor(copy / columns) * stepY,
  ]);
}

/** The shapes of one canvas_draw call, each with its copies. Everything is checked here, before any is drawn. */
export function strokesFrom(shapes: unknown, cid: string): Stroke[][] {
  if (!Array.isArray(shapes) || !shapes.length || shapes.length > MAX_SHAPES)
    throw new Error(`shapes must be a list of 1 to ${MAX_SHAPES} shapes.`);
  let strokeCount = 0,
    pointCount = 0;
  return shapes.map((shape, index) => {
    const stroke = strokeFrom(shape, index, cid),
      copies = copiesOf(shape, index);
    strokeCount += copies.length;
    pointCount += copies.length * stroke.p.length;
    if (strokeCount > MAX_STROKES) throw new Error(`At most ${MAX_STROKES} shapes at once, repeats included.`);
    if (pointCount > MAX_SAVED_POINTS)
      throw new Error('Too much pen drawing at once: fewer, shorter or thicker strokes.');
    return copies.map(([offsetX, offsetY]) => ({
      ...stroke,
      id: uuid(),
      p: stroke.p.map(([x, y]) => [x + offsetX, y + offsetY]),
    }));
  });
}
