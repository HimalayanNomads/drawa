// The path a described pen stroke takes, checked without a browser. Run: cd web && npx --yes tsx src/canvas/ink/shapegeom.check.ts
import { curveThrough } from './shapegeom';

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
console.log('shapegeom: ok');
