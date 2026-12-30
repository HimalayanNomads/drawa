// Finding and describing drawings for agents: by their own id or their group's, for canvas_list, canvas_read and the
// tools that draw (canvas/core/drawtools.ts).
import { uuid } from '../../lib/dom';
import type { Mode } from '../../lib/theme';
import type { Session } from '../../types/session';
import { type Box, canvasStrokes, siblings, strokeRect } from '../ink/inksel';
import { SHAPE_NAME } from '../ink/shapegeom';
import type { Stroke } from '../ink/stroke';
import { around } from './drawshapes';
import { shortId } from './items';
import { changed } from './view';

/** A drawing tool's answer: what it says, and the part of the canvas to show with it. */
export interface Answer {
  says: object;
  shows?: Box;
  theme?: Mode;
}

export const rounded = (box: Box): Box => ({
  x: Math.round(box.x),
  y: Math.round(box.y),
  w: Math.round(box.w),
  h: Math.round(box.h),
});
/** What a drawing is called in canvas_list. */
export const kindOf = (stroke: Stroke) => (stroke.sh ? SHAPE_NAME[stroke.sh] : stroke.t != null ? 'text' : 'pen');
/** Whose drawing it is, as agents read it: theirs, another session's, or (nothing) the user's. */
const author = (stroke: Stroke, S: Session) =>
  stroke.by === S.cid ? { mine: true } : stroke.by ? { by: 'another session' } : {};
/** A drawing as agents read it. */
const described = (stroke: Stroke, S: Session) => ({
  id: shortId(stroke.id!),
  kind: kindOf(stroke),
  ...author(stroke, S),
  ...(stroke.t ? { text: stroke.t.slice(0, 80) } : {}),
  ...rounded(strokeRect(stroke)),
});

/** The drawings an id names: one drawing, or all of a group's. Empty when there are none; throws when it's not clear
 *  which. */
export function drawingsWith(id: unknown): Stroke[] {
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

/** The drawings on the canvas for canvas_list: shapes and text, which arrows can join too, and what agents drew,
 *  each group one of them made as one entry (the user's pen strokes are left out: there can be hundreds). Naming one
 *  gives it an id, saved with the drawing. */
export function listDrawings(S: Session) {
  const list = canvasStrokes().filter(stroke => stroke.sh || stroke.t != null || stroke.by);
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
    const { by } = members[0];
    if (members.length < 2 || !by || members.some(stroke => stroke.by !== by))
      return members.map(stroke => described(stroke, S));
    const text = members.flatMap(stroke => stroke.t ?? []).join(' · ');
    return [
      {
        id: shortId(group),
        kind: 'drawing',
        ...author(members[0], S),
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
