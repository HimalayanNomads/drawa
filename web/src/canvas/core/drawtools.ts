// Claude's drawing tools (canvas_draw, canvas_redraw, canvas_erase, canvas_look): pen strokes, shapes and text on the
// canvas, made as the same strokes Draw mode makes, so they save, select, move, group and undo like yours. An agent
// changes or erases only drawings its own card made (a stroke's `by`), never yours. Drawings go by their own id or
// their group's. canvas/core/tools.ts runs the tools; drawshapes.ts reads the shapes, drawpicture.ts takes pictures.
import { asOneUndoStep } from '../../lib/actions';
import { uuid } from '../../lib/dom';
import type { Session } from '../../types/session';
import { eraseStrokes, recordStrokesAdded, startStrokeChange } from '../ink/inkactions';
import { type Box, canvasStrokes, siblings, strokeRect } from '../ink/inksel';
import { SHAPE_NAME } from '../ink/shapegeom';
import { inkPlaced, labelAt, paint, type Stroke, strokes } from '../ink/stroke';
import { textHeight, textWidth, wrapText } from '../ink/textsize';
import { pictureOf } from './drawpicture';
import {
  type Args,
  COLORS,
  choiceOf,
  FONT_SIZE,
  FONTS,
  fillOf,
  labelRoom,
  lengthOf,
  numberOf,
  PEN_WIDTHS,
  strokesFrom,
} from './drawshapes';
import { shortId } from './items';
import { nearestFree, spotBeside } from './placement';
import { changed, view } from './view';

/** A drawing tool's answer: what it says, and the part of the canvas to show with it. */
interface Answer {
  says: object;
  shows?: Box;
}

/** The box around several boxes (there can be thousands: too many to spread into Math.min). */
function around(boxes: Box[]): Box {
  let [left, top, right, bottom] = [Infinity, Infinity, -Infinity, -Infinity];
  for (const box of boxes) {
    left = Math.min(left, box.x);
    top = Math.min(top, box.y);
    right = Math.max(right, box.x + box.w);
    bottom = Math.max(bottom, box.y + box.h);
  }
  return { x: left, y: top, w: right - left, h: bottom - top };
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

/** What a drawing is called in canvas_list. */
const kindOf = (stroke: Stroke) => (stroke.sh ? SHAPE_NAME[stroke.sh] : stroke.t != null ? 'text' : 'pen');
/** A drawing as agents read it. */
const described = (stroke: Stroke, S: Session) => ({
  id: shortId(stroke.id!),
  kind: kindOf(stroke),
  ...(stroke.by === S.cid ? { mine: true } : {}),
  ...(stroke.t ? { text: stroke.t.slice(0, 80) } : {}),
  ...rounded(strokeRect(stroke)),
});

/** Where a drawing's text is, a shape's label included; null without text. */
function textBox(stroke: Stroke): Box | null {
  if (!stroke.t) return null;
  if (!stroke.sh) return strokeRect(stroke);
  const [middle, top] = labelAt(stroke),
    w = textWidth(stroke.t, stroke.fs!, stroke.hand);
  return { x: middle - w / 2, y: top, w, h: textHeight(stroke.t, stroke.fs!) };
}
/** What's wrong with these drawings' text: labels too big for their shape, and text over other text. */
function textProblems(list: Stroke[]): string[] {
  const problems: string[] = [];
  const quoted = (stroke: Stroke) => JSON.stringify(stroke.t!.slice(0, 40));
  const mine = new Set(list);
  const texts = canvasStrokes()
    .filter(stroke => stroke.t)
    .map(stroke => ({ stroke, box: textBox(stroke)! }));
  texts.forEach(({ stroke, box }, index) => {
    if (mine.has(stroke) && stroke.sh) {
      const room = labelRoom(stroke);
      if (box.w > room.w + 8 || box.h > room.h)
        problems.push(
          `${quoted(stroke)} needs ${Math.ceil(box.w)}×${Math.ceil(box.h)} but its ${kindOf(stroke)} has room for ${Math.max(0, Math.floor(room.w))}×${Math.max(0, Math.floor(room.h))}`,
        );
    }
    for (const other of texts.slice(index + 1)) {
      if (!mine.has(stroke) && !mine.has(other.stroke)) continue;
      const across = Math.min(box.x + box.w, other.box.x + other.box.w) - Math.max(box.x, other.box.x),
        down = Math.min(box.y + box.h, other.box.y + other.box.h) - Math.max(box.y, other.box.y);
      if (across > 1 && down > 1) problems.push(`${quoted(stroke)} overlaps ${quoted(other.stroke)}`);
    }
  });
  return problems.length > 10 ? [...problems.slice(0, 10), `and ${problems.length - 10} more`] : problems;
}
/** The end of a draw or redraw answer: where it is, and what's wrong with its text. */
function outcome(list: Stroke[]) {
  const box = around(list.map(strokeRect)),
    warnings = textProblems(list);
  return { box, says: { box: rounded(box), ...(warnings.length ? { warnings } : {}) } };
}

/** canvas_draw: new strokes, one undo step. */
function draw(S: Session, args: Args): Answer {
  if ((args.x == null) !== (args.y == null)) throw new Error('Pass both x and y, or neither.');
  const shapes = strokesFrom(args.shapes, S.cid),
    list = shapes.flat();
  if (args.x != null) {
    const x = numberOf(args.x, 'x'),
      y = numberOf(args.y, 'y');
    for (const stroke of list) shift(stroke, x, y);
  } else {
    const box = around(list.map(strokeRect)),
      spot = freeSpot(S.card, box);
    for (const stroke of list) shift(stroke, spot.x - box.x, spot.y - box.y);
  }
  const grouped = list.length > 1 && args.group !== false;
  if (grouped) {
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
  const { box, says } = outcome(list);
  return {
    says: {
      id: shortId((grouped ? list[0].g : list[0].id)!), // the whole drawing's (ungrouped: its first shape's)
      shapes: shapes.map(copies => ({
        id: shortId(copies[0].id!),
        kind: kindOf(copies[0]),
        ...(copies.length > 1 && grouped ? { copies: copies.length } : {}),
        ...(copies.length > 1 && !grouped ? { ids: copies.map(copy => shortId(copy.id!)) } : {}),
      })),
      ...says,
    },
    ...(args.picture === false ? {} : { shows: box }),
  };
}

/** The drawings an id names: one drawing, or all of a group's. Empty when there are none; throws when it's not clear
 *  which. */
function drawingsWith(id: unknown): Stroke[] {
  const wanted = String(id ?? '').trim();
  if (!wanted) return [];
  const onCanvas = canvasStrokes(),
    named = onCanvas.filter(stroke => stroke.id?.startsWith(wanted)),
    grouped = onCanvas.filter(stroke => stroke.g?.startsWith(wanted));
  if (named.length + new Set(grouped.map(stroke => stroke.g)).size > 1)
    throw new Error(`More than one drawing matches "${wanted}". Use a longer id.`);
  return named.length ? named : grouped;
}
/** Where a drawing is, with the ones grouped with it: null when none has this id. */
export function drawingBox(id: string): Box | null {
  const [found] = drawingsWith(id);
  return found ? around(siblings(found).map(strokeRect)) : null;
}

/** The drawings on the canvas for canvas_list: shapes and text, which arrows can join too, and what this card's agent
 *  drew, each of its groups as one entry (the user's pen strokes are left out: there can be hundreds). Naming one
 *  gives it an id, saved with the drawing. */
export function listDrawings(S: Session) {
  const list = canvasStrokes().filter(stroke => stroke.sh || stroke.t != null || stroke.by === S.cid);
  if (list.some(stroke => !stroke.id)) {
    for (const stroke of list) stroke.id ??= uuid();
    changed();
  }
  const groups = new Map<string, Stroke[]>();
  for (const stroke of list) {
    const group = stroke.g ?? stroke.id!;
    const members = groups.get(group);
    if (members) members.push(stroke);
    else groups.set(group, [stroke]);
  }
  return [...groups].flatMap(([group, members]) => {
    if (members.length < 2 || members.some(stroke => stroke.by !== S.cid))
      return members.map(stroke => described(stroke, S));
    const text = members.flatMap(stroke => stroke.t ?? []).join(' · ');
    return [
      {
        id: shortId(group),
        kind: 'drawing',
        mine: true,
        shapes: members.length,
        ...(text ? { text: text.slice(0, 80) } : {}),
        ...rounded(around(members.map(strokeRect))),
      },
    ];
  });
}

const MAX_READ = 200; // shapes listed by one canvas_read
/** canvas_read on a drawing or a group of them: its shapes, each with its id, and a picture. Null: no such drawing. */
export function readDrawing(S: Session, id: unknown): Answer | null {
  const list = drawingsWith(id);
  if (!list.length) return null;
  const shapes = list.slice(0, MAX_READ).map(stroke => described(stroke, S));
  return {
    says: { shapes, ...(list.length > MAX_READ ? { more: list.length - MAX_READ } : {}) },
    shows: around(list.map(strokeRect)),
  };
}

/** The drawings these ids name, all made by this card's agent; anything else is refused. */
function ownDrawings(S: Session, ids: unknown): Stroke[] {
  if (!Array.isArray(ids) || !ids.length) throw new Error('ids must be a list of drawing ids from canvas_list.');
  const found = ids.flatMap(id => {
    const matches = drawingsWith(id);
    if (!matches.length) throw new Error(`No drawing with id "${id}". Call canvas_list for the current ids.`);
    if (matches.some(stroke => stroke.by !== S.cid))
      throw new Error(
        `You didn't draw ${matches.length > 1 ? 'all of ' : ''}"${id}", so you can't change or erase it. Ask the user to.`,
      );
    return matches;
  });
  return notMoving([...new Set(found)]);
}
/** These drawings, unless the user is dragging one of them. */
function notMoving(list: Stroke[]) {
  if (list.some(stroke => stroke.dx != null))
    throw new Error('The user is moving that drawing right now. Try again in a moment.');
  return list;
}

/** canvas_redraw: move, resize, restyle or retype drawings in place, one undo step. */
function redraw(S: Session, args: Args): Answer {
  const list = ownDrawings(S, args.ids),
    [first] = list,
    fields = ['x', 'y', 'w', 'h', 'text', 'font', 'font_size', 'color', 'size', 'fill'];
  if (fields.every(field => args[field] == null)) throw new Error(`Nothing to change: pass ${fields.join(', ')}.`);
  // everything is checked before anything changes
  const from = pointsBox(list),
    loneText = list.length === 1 && first.t != null && !first.sh; // its w is the width to wrap to
  if ((args.w != null && !from.w && !loneText) || (args.h != null && !from.h))
    throw new Error('Text and straight lines have no width or height to change there: move them, or draw them again.');
  const x = numberOf(args.x, 'x', from.x),
    y = numberOf(args.y, 'y', from.y),
    newWidth = args.w != null ? lengthOf(args.w, 'w') : null,
    scaleX = newWidth && from.w ? newWidth / from.w : 1,
    scaleY = args.h != null ? lengthOf(args.h, 'h') / from.h : 1;
  const color = args.color != null ? choiceOf(COLORS, args.color, 'color', 'ink') : null,
    width = args.size != null ? choiceOf(PEN_WIDTHS, args.size, 'size', 'medium') : null,
    fontSize = args.font_size != null ? lengthOf(args.font_size, 'font_size') : null,
    hand = args.font != null ? choiceOf(FONTS, args.font, 'font', 'plain') : null,
    fill = args.fill != null ? fillOf(args.fill, 'fill') : null;
  const text = args.text != null ? String(args.text).trim() : null;
  if (text != null && (list.length > 1 || (first.t == null && (!first.sh || first.sh === 'line'))))
    throw new Error('text needs one shape id: a text, or a rectangle, ellipse or diamond to label.');
  if (text === '' && !first.sh) throw new Error("text can't be empty. Use canvas_erase to take it off.");
  const done = startStrokeChange(list);
  for (const stroke of list) {
    stroke.p = stroke.p.map(([pointX, pointY]) => [x + (pointX - from.x) * scaleX, y + (pointY - from.y) * scaleY]);
    if (color) stroke.c = color;
    if (width && (stroke.sh || stroke.t == null)) stroke.s = width; // a text's `s` is its font size
    if (fill && stroke.sh !== 'line' && (stroke.sh || stroke.t == null)) Object.assign(stroke, fill);
    if (hand != null && (stroke.t != null || text)) stroke.hand = hand;
    if (text != null) stroke.t = text || undefined;
    if (stroke.sh) {
      if (stroke.t) stroke.fs = fontSize ?? stroke.fs ?? FONT_SIZE;
      if (text) stroke.t = wrapText(text, stroke.fs!, labelRoom(stroke).w, stroke.hand);
    } else if (stroke.t != null) {
      stroke.s = fontSize ?? stroke.s;
      if (loneText && newWidth)
        stroke.t = wrapText(text ?? stroke.t.replaceAll('\n', ' '), stroke.s, newWidth, stroke.hand);
    }
    paint(stroke);
  }
  asOneUndoStep(() => {
    done();
    inkPlaced(list);
  });
  changed();
  const { box, says } = outcome(list);
  return {
    says: { id: shortId(first.id!), redrawn: list.length, ...says },
    ...(args.picture === false ? {} : { shows: box }),
  };
}

/** canvas_erase: take the agent's own drawings off (some, or all of them); undo brings them back. */
function erase(S: Session, args: Args): Answer {
  const list =
    args.all === true ? notMoving(canvasStrokes().filter(stroke => stroke.by === S.cid)) : ownDrawings(S, args.ids);
  eraseStrokes(...list);
  return { says: { erased: list.length } };
}

/** canvas_look: a picture of part of the canvas, or of what's on the user's screen. */
function look(_S: Session, args: Args): Answer {
  const sides = ['x', 'y', 'w', 'h'].filter(side => args[side] != null).length;
  if (sides && sides < 4) throw new Error('Pass x, y, w and h together, or none for what the user sees now.');
  const box = sides
    ? { x: numberOf(args.x, 'x'), y: numberOf(args.y, 'y'), w: lengthOf(args.w, 'w'), h: lengthOf(args.h, 'h') }
    : { x: -view.x / view.k, y: -view.y / view.k, w: innerWidth / view.k, h: innerHeight / view.k };
  return { says: { box: rounded(box) }, shows: box };
}

/** Ways to run a tool by name; each throws with a message the agent sees. */
export const drawTools = new Map<string, (S: Session, args: Args) => Answer>([
  ['canvas_draw', draw],
  ['canvas_redraw', redraw],
  ['canvas_erase', erase],
  ['canvas_look', look],
]);
/** An answer as MCP result blocks: the text first, then the picture. */
export function answerBlocks({ says, shows }: Answer) {
  const picture = shows && pictureOf(shows);
  return [
    { type: 'text' as const, text: JSON.stringify(says) },
    ...(picture ? [{ type: 'image' as const, data: picture, mimeType: 'image/png' }] : []),
  ];
}
