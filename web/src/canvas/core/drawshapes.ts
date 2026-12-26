// What an agent describes in canvas_draw (canvas/core/drawtools.ts), checked and turned into strokes.
import { uuid } from '../../lib/dom';
import { type Box, strokeRect } from '../ink/inksel';
import { arrowPath, curveThrough, SHAPES, type Shape } from '../ink/shapegeom';
import type { Stroke } from '../ink/stroke';
import { textHeight, textWidth, wrapText } from '../ink/textsize';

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

/** How much of a shape's width and height text can use: less in the round and pointed ones. */
const textShare = (sh: Shape) => (sh === 'ellipse' ? 0.7 : sh === 'diamond' ? 0.5 : 1);
/** The room for text inside a shape. */
export function labelRoom(stroke: Stroke) {
  const [[x0, y0], [x1, y1]] = stroke.p,
    share = textShare(stroke.sh!);
  return { w: (Math.abs(x1 - x0) - stroke.s) * share - 8, h: (Math.abs(y1 - y0) - stroke.s) * share };
}
const LABEL_MARGIN = 16; // around a label, in a shape sized to fit it

/** The box around several boxes (there can be thousands: too many to spread into Math.min). */
export function around(boxes: Box[]): Box {
  let [left, top, right, bottom] = [Infinity, Infinity, -Infinity, -Infinity];
  for (const box of boxes) {
    left = Math.min(left, box.x);
    top = Math.min(top, box.y);
    right = Math.max(right, box.x + box.w);
    bottom = Math.max(bottom, box.y + box.h);
  }
  return { x: left, y: top, w: right - left, h: bottom - top };
}
/** Shift points by an offset. */
export const shift = (stroke: Stroke, offsetX: number, offsetY: number) => {
  stroke.p = stroke.p.map(([x, y]) => [x + offsetX, y + offsetY]);
  stroke.bb = undefined;
};

/** Which point of a shape its x and y are, as shares of its width and height. */
const ANCHORS: Record<string, Point> = {
  'top-left': [0, 0],
  top: [0.5, 0],
  'top-right': [1, 0],
  left: [0, 0.5],
  center: [0.5, 0.5],
  right: [1, 0.5],
  'bottom-left': [0, 1],
  bottom: [0.5, 1],
  'bottom-right': [1, 1],
};
const ALIGNS: Record<string, number> = { start: 0, center: 0.5, end: 1 };

/** Where a shape is asked to be. In a row or a column the layout decides, so x and y can be left out. */
function placeOf(shape: Args, path: string, inLayout: boolean) {
  const [shareX, shareY] = choiceOf(ANCHORS, shape.anchor, `${path}.anchor`, 'top-left');
  return {
    x: numberOf(shape.x, `${path}.x`, inLayout ? 0 : undefined),
    y: numberOf(shape.y, `${path}.y`, inLayout ? 0 : undefined),
    shareX,
    shareY,
  };
}

/** One shape as Claude describes it, as a stroke (not on the canvas yet). */
function strokeFrom(shape: Args, path: string, cid: string, inLayout: boolean): Stroke {
  const name = (field: string) => `${path}.${field}`;
  const kind = String(shape.kind);
  const width = choiceOf(PEN_WIDTHS, shape.size, name('size'), 'medium');
  const text = typeof shape.text === 'string' ? shape.text.trim() : '';
  const hand = choiceOf(FONTS, shape.font, name('font'), 'plain'),
    fill = fillOf(shape.fill, name('fill'));
  const base = { c: choiceOf(COLORS, shape.color, name('color'), 'ink'), s: width, sim: false, id: uuid(), by: cid };
  if (kind === 'pen' || kind === 'arrow') {
    const line = curveThrough(pointsOf(shape.points, name('points')), width * 1.5, shape.straight === true);
    if (kind === 'pen') return { ...base, p: line, ...(fill.f ? fill : {}) };
    const [start, end] = [line[0], line[line.length - 1]],
      headLength = Math.min(8 + width * 2, Math.max(4, Math.hypot(end[0] - start[0], end[1] - start[1]) / 2));
    return { ...base, p: arrowPath(line, headLength, width, shape.both_ends === true) };
  }
  if (kind === 'line') {
    const points = pointsOf(shape.points, name('points'));
    if (points.length !== 2) throw new Error(`${name('points')}: a line has exactly two; use pen for more.`);
    return { ...base, sh: 'line', p: points };
  }
  if (kind !== 'text' && !isShape(kind))
    throw new Error(`${name('kind')} must be one of: pen, arrow, text, ${SHAPES.join(', ')}, row, column.`);
  const { x, y, shareX, shareY } = placeOf(shape, path, inLayout),
    fontSize = lengthOf(shape.font_size, name('font_size'), FONT_SIZE);
  if (kind === 'text') {
    if (!text) throw new Error(`${name('text')} is required for text.`);
    const wrapped = shape.w == null ? text : wrapText(text, fontSize, lengthOf(shape.w, name('w')), hand),
      top = y - shareY * textHeight(wrapped, fontSize);
    if (shareX === 0.5) return { ...base, hand, mid: true, s: fontSize, p: [[x, top]], t: wrapped }; // stays centered when retyped
    return { ...base, hand, s: fontSize, p: [[x - shareX * textWidth(wrapped, fontSize, hand), top]], t: wrapped };
  }
  // a side left out fits the label
  const share = textShare(kind),
    fitted = (size: number) => Math.ceil((size + 8) / share + width + LABEL_MARGIN);
  const w = lengthOf(shape.w, name('w'), text ? fitted(textWidth(text, fontSize, hand)) : undefined);
  const label = text && wrapText(text, fontSize, (w - width) * share - 8, hand);
  const h = lengthOf(shape.h, name('h'), text ? fitted(textHeight(label, fontSize)) : undefined);
  const [left, top] = [x - shareX * w, y - shareY * h];
  return {
    ...base,
    sh: kind,
    p: [
      [left, top],
      [left + w, top + h],
    ],
    ...(fill.f ? fill : {}),
    ...(label ? { hand, t: label, fs: fontSize } : {}),
  };
}

/** How far each copy of a shape is from the first (`repeat`: a grid); just the shape itself without one. */
function copiesOf(shape: Args, path: string): Point[] {
  if (shape.repeat == null) return [[0, 0]];
  const name = (field: string) => `${path}.repeat.${field}`;
  const grid = shape.repeat as Args;
  const columns = numberOf(grid.columns, name('columns'), 1),
    rows = numberOf(grid.rows, name('rows'), 1);
  if (![columns, rows].every(count => Number.isInteger(count) && count >= 1 && count <= MAX_STROKES))
    throw new Error(`${name('columns')} and rows must be whole numbers from 1 to ${MAX_STROKES}.`);
  if (columns * rows > MAX_STROKES) throw new Error(`${path}: at most ${MAX_STROKES} copies.`);
  const stepX = numberOf(grid.dx, name('dx'), columns > 1 ? undefined : 0),
    stepY = numberOf(grid.dy, name('dy'), rows > 1 ? undefined : 0);
  return Array.from({ length: columns * rows }, (_, copy) => [
    (copy % columns) * stepX,
    Math.floor(copy / columns) * stepY,
  ]);
}

/** One shape of a canvas_draw call, made: its strokes (its copies too), and for a row or a column the shapes in it. */
export interface Drawn {
  kind: string;
  strokes: Stroke[];
  copies: number;
  inside?: Drawn[];
}
const boxOf = (list: Stroke[]) => around(list.map(strokeRect));

/** Shapes side by side or stacked, each by its real size: `gap` apart, lined up across. */
function laidOut(shape: Args, path: string, cid: string, inLayout: boolean): Drawn {
  const across = shape.kind === 'row';
  const gap = numberOf(shape.gap, `${path}.gap`, 16),
    align = choiceOf(ALIGNS, shape.align, `${path}.align`, 'center'),
    place = placeOf(shape, path, inLayout);
  const inside = drawnFrom(shape.shapes, `${path}.shapes`, cid, true);
  const boxes = inside.map(one => boxOf(one.strokes)),
    thickness = Math.max(...boxes.map(box => (across ? box.h : box.w)));
  let along = 0;
  inside.forEach((one, index) => {
    const box = boxes[index],
      off = (thickness - (across ? box.h : box.w)) * align;
    for (const stroke of one.strokes) shift(stroke, (across ? along : off) - box.x, (across ? off : along) - box.y);
    along += (across ? box.w : box.h) + gap;
    const [text] = one.strokes;
    if (!across && align === 0.5 && one.kind === 'text' && !text.mid) {
      for (const copy of one.strokes) {
        shift(copy, strokeRect(copy).w / 2, 0);
        copy.mid = true; // its own lines are centered too
        copy.bb = undefined;
      }
    }
  });
  const strokes = inside.flatMap(one => one.strokes),
    whole = boxOf(strokes);
  for (const stroke of strokes)
    shift(stroke, place.x - whole.x - place.shareX * whole.w, place.y - whole.y - place.shareY * whole.h);
  return { kind: String(shape.kind), strokes, copies: 1, inside };
}

/** The shapes of a canvas_draw call, or of a row or column in it. */
function drawnFrom(shapes: unknown, path: string, cid: string, inLayout: boolean): Drawn[] {
  if (!Array.isArray(shapes) || !shapes.length || shapes.length > MAX_SHAPES)
    throw new Error(`${path} must be a list of 1 to ${MAX_SHAPES} shapes.`);
  if (path.split('.').length > 8) throw new Error('Rows and columns are nested too deep.');
  return shapes.map((shape: Args, index) => {
    const at = `${path}[${index}]`;
    if (!shape || typeof shape !== 'object') throw new Error(`${at} must be an object.`);
    const drawn: Drawn =
      shape.kind === 'row' || shape.kind === 'column'
        ? laidOut(shape, at, cid, inLayout)
        : { kind: String(shape.kind), strokes: [strokeFrom(shape, at, cid, inLayout)], copies: 1 };
    const [, ...offsets] = copiesOf(shape, at);
    if (drawn.strokes.length * (offsets.length + 1) > MAX_STROKES) tooMany();
    const more = offsets.flatMap(([offsetX, offsetY]) =>
      drawn.strokes.map(stroke => ({
        ...stroke,
        id: uuid(),
        p: stroke.p.map(([x, y]) => [x + offsetX, y + offsetY]),
        bb: undefined,
      })),
    );
    return { ...drawn, strokes: [...drawn.strokes, ...more], copies: offsets.length + 1 };
  });
}
const tooMany = () => {
  throw new Error(`At most ${MAX_STROKES} shapes at once, repeats included.`);
};

/** The shapes of one canvas_draw call. Everything is checked here, before any is drawn. */
export function shapesFrom(shapes: unknown, cid: string): Drawn[] {
  const drawn = drawnFrom(shapes, 'shapes', cid, false),
    strokes = drawn.flatMap(one => one.strokes);
  if (strokes.length > MAX_STROKES) tooMany();
  if (strokes.reduce((total, stroke) => total + stroke.p.length, 0) > MAX_SAVED_POINTS)
    throw new Error('Too much pen drawing at once: fewer, shorter or thicker strokes.');
  return drawn;
}
