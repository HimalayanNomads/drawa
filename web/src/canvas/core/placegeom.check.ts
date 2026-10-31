// Lane placement and Tidy, checked without a browser. Run: cd web && npx --yes tsx src/canvas/core/placegeom.check.ts
import { laneSlot, snap, tidyLane } from './placegeom';

const eq = (got: unknown, want: unknown, what: string) => {
  const g = JSON.stringify(got),
    w = JSON.stringify(want);
  if (g !== w) throw new Error(`${what}: got ${g}, want ${w}`);
};
const card = { x: 0, y: 0, w: 460, h: 608 };

eq(snap(7), 0, 'snaps down to the grid');
eq(snap(9), 16, 'snaps up to the grid');
eq(
  laneSlot(card, [card], 416, 320),
  { x: 496, y: 0, w: 416, h: 320 },
  'an empty lane: right of the source, a GAP (or a bit more, on the grid) away, top-aligned',
);
eq(
  laneSlot(card, [card, { x: 496, y: 0, w: 416, h: 320 }], 256, 200),
  { x: 496, y: 352, w: 256, h: 200 },
  'the next one stacks below the last',
);
eq(
  laneSlot(card, [card, { x: 496, y: 0, w: 416, h: 100 }, { x: 496, y: 500, w: 416, h: 100 }], 256, 200),
  { x: 496, y: 128, w: 256, h: 200 },
  'a gap that fits is filled',
);
eq(
  laneSlot(card, [card, { x: 496, y: 0, w: 416, h: 100 }, { x: 496, y: 200, w: 416, h: 100 }], 256, 200),
  { x: 496, y: 336, w: 256, h: 200 },
  'a gap too small is skipped',
);
eq(
  laneSlot(card, [card, { x: 300, y: 0, w: 400, h: 100 }], 256, 200),
  { x: 496, y: 128, w: 256, h: 200 },
  'a wide window reaching into the column counts too',
);
eq(
  laneSlot(card, [card, { x: 1200, y: 0, w: 400, h: 100 }, { x: 496, y: -500, w: 416, h: 400 }], 256, 200),
  { x: 496, y: 0, w: 256, h: 200 },
  'windows out of the column, or above the source, leave the top slot free',
);
eq(
  tidyLane({ x: 5, y: 9, w: 460, h: 608 }, [
    { x: 900, y: 40, w: 416, h: 300 },
    { x: 0, y: 900, w: 256, h: 34 },
  ]),
  [
    { x: 0, y: 16, w: 460, h: 608 },
    { x: 496, y: 16, w: 416, h: 300 },
    { x: 496, y: 352, w: 256, h: 34 },
  ],
  'tidy: the source on the grid, its windows in one column to its right, GAP apart',
);
console.log('placegeom: ok');
