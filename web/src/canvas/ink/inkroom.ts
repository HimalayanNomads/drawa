// How much room drawings take up when Drawa looks for a free spot, as plain geometry (no DOM): inksel.ts `inkRoom` feeds
// it the strokes, and inkroom.check.ts checks it without a browser.
import type { Rect } from '../core/items';

/** One drawn thing. `line`: the rects along its line, when you can see through what's inside it (a pen stroke, an arrow,
 *  a shape without a fill); `outline`: that line goes round an area (a shape); `label`: its text's box. */
export interface Mark {
  box: Rect;
  group?: string;
  line?: () => Rect[];
  outline?: boolean;
  label?: Rect;
}

const touches = (a: Rect, b: Rect) => a.x < b.x + b.w && b.x < a.x + a.w && a.y < b.y + b.h && b.y < a.y + a.h;
const holds = (a: Rect, b: Rect) => b.x >= a.x && b.y >= a.y && b.x + b.w <= a.x + a.w && b.y + b.h <= a.y + a.h;
const around = (rects: Rect[]): Rect => {
  const x = Math.min(...rects.map(r => r.x)),
    y = Math.min(...rects.map(r => r.y));
  return {
    x,
    y,
    w: Math.max(...rects.map(r => r.x + r.w)) - x,
    h: Math.max(...rects.map(r => r.y + r.h)) - y,
  };
};

/** Small rects along a line through `points`, so a long diagonal takes the room it covers, not the box around it. */
export function along(points: number[][], reach = 64): Rect[] {
  const out: Rect[] = [];
  let [x0, y0] = points[0],
    [x1, y1] = points[0];
  const end = () => out.push({ x: x0, y: y0, w: x1 - x0, h: y1 - y0 });
  let [fromX, fromY] = points[0];
  for (const [toX, toY] of points.slice(1)) {
    const steps = Math.max(1, Math.ceil(Math.max(Math.abs(toX - fromX), Math.abs(toY - fromY)) / reach));
    for (let step = 1; step <= steps; step++) {
      const x = fromX + ((toX - fromX) * step) / steps,
        y = fromY + ((toY - fromY) * step) / steps;
      const w = Math.max(x1, x) - Math.min(x0, x),
        h = Math.max(y1, y) - Math.min(y0, y);
      if (Math.max(w, h) > reach) {
        end();
        // the next rect starts where this one's line got to, so there's no gap between them
        const lastX = fromX + ((toX - fromX) * (step - 1)) / steps,
          lastY = fromY + ((toY - fromY) * (step - 1)) / steps;
        x0 = x1 = lastX;
        y0 = y1 = lastY;
      }
      x0 = Math.min(x0, x);
      y0 = Math.min(y0, y);
      x1 = Math.max(x1, x);
      y1 = Math.max(y1, y);
    }
    fromX = toX;
    fromY = toY;
  }
  end();
  return out;
}

/** The rects `marks` take up for something made by `source` (a card), or wanted at `spot`. An outline around it takes
 *  only its line, so there's room inside. A group of shapes is one drawing, gaps included, unless `source` is on it.
 *  Drawings on any of `under` are marks on those windows and take nothing. */
export function roomTaken(marks: Mark[], source: Rect | null, spot?: Rect, under: Rect[] = []): Rect[] {
  const about = source ?? spot;
  const inked = (mark: Mark): Rect[] =>
    mark.line ? [...mark.line(), ...(mark.label ? [mark.label] : [])] : [mark.box];
  const parts = (mark: Mark) => (mark.outline && !(about && holds(mark.box, about)) ? [mark.box] : inked(mark));
  const drawings = new Map<unknown, Mark[]>();
  for (const mark of marks) {
    const key = mark.group ?? mark,
      drawing = drawings.get(key);
    if (drawing) drawing.push(mark);
    else drawings.set(key, [mark]);
  }
  return [...drawings.values()].flatMap(drawing => {
    const box = around(drawing.map(mark => mark.box));
    if (under.some(r => touches(box, r)) && drawing.flatMap(inked).some(part => under.some(r => touches(part, r))))
      return [];
    return drawing.length > 1 && !(source && touches(box, source)) ? [box] : drawing.flatMap(parts);
  });
}
