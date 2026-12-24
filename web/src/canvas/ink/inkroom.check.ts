// The room drawings take, checked without a browser. Run: cd web && npx --yes tsx src/canvas/ink/inkroom.check.ts
import { along, type Mark, roomTaken } from './inkroom';

const eq = (got: unknown, want: unknown, what: string) => {
  if (JSON.stringify(got) !== JSON.stringify(want))
    throw new Error(`${what}: got ${JSON.stringify(got)}, want ${JSON.stringify(want)}`);
};
const hits = (rects: { x: number; y: number; w: number; h: number }[], x: number, y: number) =>
  rects.some(r => x >= r.x - 0.01 && x <= r.x + r.w + 0.01 && y >= r.y - 0.01 && y <= r.y + r.h + 0.01);

{
  const line = along([
    [0, 0],
    [1000, 1000],
  ]);
  eq(
    line.every(r => r.w <= 64 && r.h <= 64),
    true,
    'a long diagonal is cut into small rects',
  );
  for (let at = 0; at <= 1000; at += 7) eq(hits(line, at, at), true, `no gap in the line at ${at}`);
  eq(hits(line, 900, 100), false, 'the corner beside the diagonal is free');
  eq(along([[5, 6]]), [{ x: 5, y: 6, w: 0, h: 0 }], 'a dot');
}
const card = { x: 100, y: 100, w: 200, h: 200 };
const ring: Mark = {
  box: { x: 0, y: 0, w: 1000, h: 800 },
  outline: true,
  line: () => [{ x: 0, y: 0, w: 1000, h: 0 }],
};
eq(roomTaken([ring], card), [{ x: 0, y: 0, w: 1000, h: 0 }], 'an outline around the card takes only its line');
eq(roomTaken([ring], null, card), [{ x: 0, y: 0, w: 1000, h: 0 }], 'and one around the wanted spot');
eq(roomTaken([ring], { ...card, x: 2000 }), [ring.box], 'an outline elsewhere takes all of it');
eq(
  roomTaken([{ ...ring, label: { x: 450, y: 390, w: 100, h: 20 } }], card).length,
  2,
  "an outline's label takes room too",
);
eq(roomTaken([{ box: ring.box }], card), [ring.box], 'a filled shape takes all of it, even around the card');
{
  const left: Mark = { box: { x: 500, y: 0, w: 50, h: 50 }, group: 'g' },
    right: Mark = { box: { x: 900, y: 300, w: 50, h: 50 }, group: 'g' };
  const whole = { x: 500, y: 0, w: 450, h: 350 };
  eq(roomTaken([left, right], card), [whole], 'a group is one drawing, gaps included');
  eq(roomTaken([left, right], null, { x: 600, y: 100, w: 10, h: 10 }), [whole], 'also when the spot is in its gap');
  eq(roomTaken([left, right], { x: 600, y: 100, w: 10, h: 10 }), [left.box, right.box], 'unless the card is on it');
}
eq(roomTaken([{ box: { x: 250, y: 250, w: 100, h: 100 } }], card, undefined, [card]), [], 'a mark on a tidied window');
eq(roomTaken([ring], null, undefined, [card]), [ring.box], 'an outline around a tidied window, not on it');
console.log('inkroom: ok');
