// Claude's drawing tools (canvas_draw, canvas_redraw, canvas_erase, canvas_erase_others, canvas_look): pen strokes, shapes and text on the
// canvas, made as the same strokes Draw mode makes, so they save, select, move, group and undo like yours. An agent
// changes or erases only drawings its own card made (a stroke's `by`); any other goes only through canvas_erase_others,
// which you approve. Drawings go by their own id or
// their group's. canvas/core/tools.ts runs the tools; drawfind.ts finds drawings, drawshapes.ts reads the shapes, drawpicture.ts takes pictures.
import { asOneUndoStep } from '../../lib/actions';
import { button, ICON, iconButton, notice, uuid } from '../../lib/dom';
import { isDark, type Mode } from '../../lib/theme';
import type { Session } from '../../types/session';
import { eraseStrokes, recordStrokesAdded, startStrokeChange } from '../ink/inkactions';
import { type Box, canvasStrokes, strokeRect } from '../ink/inksel';
import { inkPlaced, labelAt, paint, type Stroke, strokes } from '../ink/stroke';
import { textHeight, textWidth, wrapText } from '../ink/textsize';
import { type Answer, drawingsWith, kindOf, rounded } from './drawfind';
import { pictureOf } from './drawpicture';
import {
  type Args,
  around,
  COLORS,
  choiceOf,
  type Drawn,
  FONT_SIZE,
  FONTS,
  fillOf,
  labelRoom,
  lengthOf,
  numberOf,
  PEN_WIDTHS,
  shapesFrom,
  shift,
} from './drawshapes';
import { rect, shortId } from './items';
import { nearestFree, revealRect, seenNow, shareInView, showRect, spotBeside } from './placement';
import { changed, onChange } from './view';

/** The box around strokes' own points, without the pen's width (text: its corner only). */
const pointsBox = (list: Stroke[]) => around(list.flatMap(stroke => stroke.p.map(([x, y]) => ({ x, y, w: 0, h: 0 }))));
/** A free spot for a drawing beside the card. Window placement doesn't know about ink, so step below any in the way.
 *  ponytail: gives up after 50 drawings in a row and overlaps; teach nearestFree about strokes if that happens. */
function freeSpot(card: HTMLElement, box: Box): Box {
  const follow = shareInView(rect(card)) > 0; // you're looking at the card: the view goes along, as for its windows
  let spot: Box = spotBeside(card, box.w, box.h);
  spot = { ...spot, w: box.w, h: box.h }; // spotBeside narrows windows on a phone; a drawing keeps its size
  for (let attempt = 0; attempt < 50; attempt++) {
    const inTheWay = canvasStrokes(spot);
    if (!inTheWay.length) break;
    const taken = around(inTheWay.map(strokeRect));
    spot = nearestFree({ ...spot, y: taken.y + taken.h + 32 });
  }
  if (follow) revealRect(spot);
  return spot;
}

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
    warnings = textProblems(list),
    share = shareInView(box);
  if (share < 0.95) {
    warnings.push(
      `${share < 0.05 ? "The user can't see this: it's outside their view" : `The user sees only ${Math.round(share * 100)}% of this`}. They see ${JSON.stringify(rounded(seenNow()))}. Move it there with canvas_redraw, or tell them it's elsewhere (they have a Show button).`,
    );
  }
  offerToShow(share < 0.5 ? box : null);
  return { box, says: { box: rounded(box), ...(warnings.length ? { warnings } : {}) } };
}
let offer: { message: HTMLElement; box: Box } | null = null;
/** Tell you about a drawing outside your view, with a button that goes there; gone once you've seen it. One at a time:
 *  the newest. Null takes it away. */
function offerToShow(box: Box | null) {
  offer?.message.remove();
  offer = null;
  if (!box) return;
  const show = button('Show', '', () => {
    showRect(box);
    offerToShow(null);
  });
  const dismiss = iconButton(ICON.x, 'Dismiss', () => offerToShow(null));
  offer = { message: notice('A new drawing is outside your view.', show, dismiss), box };
}
onChange(() => {
  if (offer && shareInView(offer.box) >= 0.5) offerToShow(null);
});

/** A shape just drawn, as the answer names it; one a row or column placed says where it went. */
function madeShape({ kind, strokes: made, copies, inside }: Drawn, grouped: boolean, placed = false): object {
  if (inside)
    return { kind, shapes: inside.map(one => madeShape(one, grouped, true)), ...(copies > 1 ? { copies } : {}) };
  return {
    id: shortId(made[0].id!),
    kind,
    ...(placed ? { box: rounded(strokeRect(made[0])) } : {}),
    ...(copies > 1 && grouped ? { copies } : {}),
    ...(copies > 1 && !grouped ? { ids: made.map(copy => shortId(copy.id!)) } : {}),
  };
}

/** canvas_draw: new strokes, one undo step. */
function draw(S: Session, args: Args): Answer {
  if ((args.x == null) !== (args.y == null)) throw new Error('Pass both x and y, or neither.');
  const shapes = shapesFrom(args.shapes, S.cid),
    list = shapes.flatMap(shape => shape.strokes);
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
      shapes: shapes.map(shape => madeShape(shape, grouped)),
      ...says,
    },
    ...(args.picture === false ? {} : { shows: box }),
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
        `You didn't draw ${matches.length > 1 ? 'all of ' : ''}"${id}", so you can't change or erase it. If the user asks you to erase it, use canvas_erase_others: they approve it.`,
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
  const loneText = list.length === 1 && first.t != null && !first.sh, // its w is the width to wrap to
    from = loneText ? { ...strokeRect(first), w: 0, h: 0 } : pointsBox(list);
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

/** What canvas_erase_others would take off: the drawings named by id, or every one wholly inside a region. */
function anyDrawings(args: Args): Stroke[] {
  if (Array.isArray(args.ids) && args.ids.length)
    return [
      ...new Set(
        args.ids.flatMap(id => {
          const found = drawingsWith(id);
          if (!found.length) throw new Error(`No drawing with id "${id}". Call canvas_list for the current ids.`);
          return found;
        }),
      ),
    ];
  const { x, y, w, h } = regionOf(args) ?? {};
  if (x == null || y == null || w == null || h == null) throw new Error('Pass ids, or a region: x, y, w and h.');
  const list = canvasStrokes({ x, y, w, h }).filter(stroke => {
    const box = strokeRect(stroke);
    return box.x >= x && box.y >= y && box.x + box.w <= x + w && box.y + box.h <= y + h;
  });
  if (!list.length) throw new Error('No drawing is wholly inside that region.');
  return list;
}
/** For the approval prompt: what would really be erased, worked out here rather than taken from the agent, and what
 *  shows it on the canvas. */
export function erasePreview(args: Args): { text: string; show?: () => void } {
  try {
    const list = anyDrawings(args),
      yours = list.filter(stroke => !stroke.by).length,
      words = list.flatMap(stroke => stroke.t ?? []).join(' \u00b7 ');
    const whose = [yours && `${yours} you drew`, list.length - yours && `${list.length - yours} drawn by sessions`];
    return {
      text: `Erases ${list.length} shape${list.length === 1 ? '' : 's'}: ${whose.filter(Boolean).join(', ')}.${words ? ` Text in them: ${words.replace(/\s+/g, ' ').slice(0, 200)}.` : ''} Undo (Ctrl+Z) brings them back.`,
      show: () => showRect(around(list.map(strokeRect))),
    };
  } catch (error) {
    return { text: (error as Error).message };
  }
}
/** canvas_erase_others: take off drawings whoever made them, once the user allowed it (the normal approval prompt). */
function eraseOthers(_S: Session, args: Args): Answer {
  const list = notMoving(anyDrawings(args));
  eraseStrokes(...list);
  return { says: { erased: list.length } };
}

/** The region a call names with x, y, w and h, or null when it names none. */
function regionOf(args: Args): Box | null {
  const sides = ['x', 'y', 'w', 'h'].filter(side => args[side] != null).length;
  if (!sides) return null;
  if (sides < 4) throw new Error('Pass x, y, w and h together.');
  return { x: numberOf(args.x, 'x'), y: numberOf(args.y, 'y'), w: lengthOf(args.w, 'w'), h: lengthOf(args.h, 'h') };
}
const THEMES: Record<string, Mode> = { light: 'light', dark: 'dark' };

/** canvas_look: a picture of part of the canvas, or of what's on the user's screen. */
function look(_S: Session, args: Args): Answer {
  const now: Mode = isDark() ? 'dark' : 'light',
    theme = choiceOf(THEMES, args.theme, 'theme', now);
  const box = regionOf(args) ?? seenNow();
  return { says: { box: rounded(box), theme, user_theme: now }, shows: box, theme };
}

/** Ways to run a tool by name; each throws with a message the agent sees. */
export const drawTools = new Map<string, (S: Session, args: Args) => Answer>([
  ['canvas_draw', draw],
  ['canvas_redraw', redraw],
  ['canvas_erase', erase],
  ['canvas_erase_others', eraseOthers],
  ['canvas_look', look],
]);
/** An answer as MCP result blocks: the text first, then the picture. */
export function answerBlocks({ says, shows, theme }: Answer) {
  const picture = shows && pictureOf(shows, theme);
  return [
    { type: 'text' as const, text: JSON.stringify(says) },
    ...(picture ? [{ type: 'image' as const, data: picture, mimeType: 'image/png' }] : []),
  ];
}
