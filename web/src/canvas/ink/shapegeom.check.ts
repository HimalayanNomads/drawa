// The paths described pen strokes and arrows take, checked without a browser. Run: cd web && npx --yes tsx src/canvas/ink/shapegeom.check.ts
import { arrowPath, curveThrough } from './shapegeom';

const ok = (condition: boolean, what: string) => {
  if (!condition) throw new Error(what);
};
const through: [number, number][] = [
  [0, 0],
  [100, 50],
  [200, 0],
];
for (const straight of [false, true]) {
  const path = curveThrough(through, 6, straight);
  for (const [x, y] of through)
    ok(
      path.some(point => Math.hypot(point[0] - x, point[1] - y) < 1e-6),
      `passes through ${x},${y} (straight: ${straight})`,
    );
  ok(
    path.slice(1).every((point, index) => Math.hypot(point[0] - path[index][0], point[1] - path[index][1]) < 12),
    `no big gaps (straight: ${straight})`,
  );
}
ok(
  curveThrough(through, 6, true).every(([x, y]) => Math.abs(y - (x <= 100 ? x / 2 : 100 - x / 2)) < 1e-6),
  'straight pieces stay on their lines',
);
ok(
  curveThrough(
    [
      [0, 0],
      [1e6, 0],
    ],
    3,
  ).length <= 1002,
  'a huge stroke stays small in the saved layout',
);
ok(
  curveThrough(
    [
      [5, 5],
      [5, 5],
    ],
    6,
  ).every(point => point.every(Number.isFinite)),
  'a repeated point is fine',
);
const shaft = curveThrough(
  [
    [0, 0],
    [100, 0],
  ],
  6,
  true,
);
for (const both of [false, true]) {
  const arrow = arrowPath(shaft, 16, 6, both);
  const near = (x: number, y: number) => arrow.some(point => Math.hypot(point[0] - x, point[1] - y) < 0.5);
  ok(near(86, 7.7) && near(86, -7.7), `a head points right at the end (both: ${both})`);
  ok(near(14, 7.7) === both && near(14, -7.7) === both, `a head at the start only when asked (both: ${both})`);
  ok(
    arrow.every(([x]) => x > -1e-6 && x < 100 + 1e-6),
    `no head sticks out past the ends (both: ${both})`,
  );
}
console.log('shapegeom: ok');
