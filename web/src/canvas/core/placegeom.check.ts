// Lane placement and Tidy, checked without a browser. Run: cd web && npx --yes tsx src/canvas/core/placegeom.check.ts
import { AGENT_H, GAP, LANE_H, laneOrder, laneSlot, snap, snapUp, tidyLane, W } from './placegeom';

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
eq(
  laneSlot(card, [card, { x: 496, y: 0, w: 416, h: 320 }, { x: 496, y: 352, w: 256, h: 200 }], 256, 200),
  { x: 944, y: 0, w: 256, h: 200 },
  'past the lane height: a new column right of the widest, top-aligned',
);
eq(
  laneSlot(card, [card], 416, 700),
  { x: 496, y: 0, w: 416, h: 700 },
  'too tall for the lane: an empty column takes it',
);
eq(
  laneSlot(card, [card, { x: 496, y: 0, w: 416, h: 320 }], 416, 700),
  { x: 944, y: 0, w: 416, h: 700 },
  'too tall, column taken: the next column',
);
eq(
  laneSlot(card, [card, { x: 496, y: 0, w: 416, h: 700 }], 256, 200),
  { x: 944, y: 0, w: 256, h: 200 },
  'nothing stacks under a too-tall window',
);
eq(
  laneSlot({ x: 0, y: 0, w: 460, h: 1000 }, [{ x: 496, y: 0, w: 416, h: 700 }], 256, 200),
  { x: 496, y: 736, w: 256, h: 200 },
  'a taller source makes a taller lane',
);
eq(
  tidyLane(card, [
    { x: 0, y: 0, w: 416, h: 300 },
    { x: 0, y: 0, w: 256, h: 200 },
    { x: 0, y: 0, w: 300, h: 100 },
    { x: 0, y: 0, w: 416, h: 700 },
    { x: 0, y: 0, w: 256, h: 50 },
  ]).map(r => [r.x, r.y]),
  [
    [0, 0],
    [496, 0],
    [496, 336],
    [944, 0],
    [1280, 0],
    [1728, 0],
  ],
  'tidy wraps at the lane height; a too-tall window has its column alone',
);
eq(
  tidyLane(card, [{ x: 0, y: 0, w: 416, h: 300 }], [{ x: 600, y: 100, w: 300, h: 100 }]).map(r => [r.x, r.y]),
  [
    [0, 0],
    [496, 224],
  ],
  'tidy steps round another window in the lane',
);
eq(
  tidyLane({ x: 5, y: 9, w: 460, h: 608 }, [{ x: 0, y: 0, w: 416, h: 300 }], [], true).map(r => [r.x, r.y]),
  [
    [5, 9],
    [501, 9],
  ],
  'a locked card stays put and its lane lines up with where it is',
);
{
  // Tidy twice: the second changes nothing, even once the lane has wrapped
  const once = (rects: { x: number; y: number; w: number; h: number }[]) => {
    const order = laneOrder(rects),
      to = tidyLane(
        card,
        order.map(index => rects[index]),
      ),
      out = [...rects];
    order.forEach((index, slot) => (out[index] = to[slot + 1]));
    return out;
  };
  const messy = [
    { x: 900, y: 40, w: 416, h: 320 },
    { x: 500, y: 700, w: 256, h: 300 },
    { x: 600, y: 10, w: 416, h: 280 },
    { x: 1400, y: 300, w: 256, h: 200 },
    { x: 520, y: 400, w: 416, h: 260 },
  ];
  const first = once(messy);
  eq(new Set(first.map(spot => spot.x)).size > 1, true, 'the messy lane wraps');
  eq(once(first), first, 'tidying a tidy lane changes nothing');
}
{
  // a card's sub-agents stack in its lane: two per column at the default size, not one column each
  const placed: { x: number; y: number; w: number; h: number }[] = [card];
  for (let index = 0; index < 3; index++) placed.push(laneSlot(card, placed, W.L, AGENT_H));
  eq(2 * AGENT_H + snapUp(GAP) <= LANE_H, true, 'two agent windows fit in a lane (their gap on the grid)');
  eq(
    placed.slice(1).map(spot => [spot.x, spot.y]),
    [
      [496, 0],
      [496, 320],
      [992, 0],
    ],
    'agents: two stacked, the third wraps',
  );
}
console.log('placegeom: ok');
