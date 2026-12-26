// A picture of a canvas window as you see it, with whatever was drawn on it: its own ink (inside it) and canvas
// strokes that cross it. Used to show Claude drawings: plan feedback, and canvas_read on any item.

import { strokesIn } from '../ink/inksel';
import { hasInk } from '../ink/stroke';
import { rect } from './items';

/** PNG (base64) of `el` plus the ink on and over it. Without `always`, null when nothing was drawn there.
 *  `skip`: classes of parts left out of the picture (buttons, form fields). */
export async function snapshot(el: HTMLElement, o: { always?: boolean; skip?: string[] } = {}): Promise<string | null> {
  const r = rect(el),
    strokes = strokesIn(r);
  if (!o.always && !strokes.length && !hasInk(el)) return null;
  const skip = ['grip', ...(o.skip ?? [])];
  const { toCanvas } = await import('html-to-image'); // big: loaded on first use
  const restoreInk = inlineInkStyles(el);
  const canvas = await toCanvas(el, {
    pixelRatio: 1.5,
    backgroundColor: getComputedStyle(el.querySelector('.win-b') ?? el).backgroundColor,
    // static: an absolutely positioned root renders blank in html-to-image's picture (even at left/top 0)
    style: { position: 'static', left: '0', top: '0', transform: 'none', margin: '0' },
    filter: n => !(n instanceof HTMLElement && skip.some(c => n.classList.contains(c))),
  }).finally(restoreInk);
  const ctx = canvas.getContext('2d')!;
  ctx.scale(canvas.width / el.offsetWidth, canvas.height / el.offsetHeight);
  ctx.translate(-r.x, -r.y); // canvas strokes are in world coordinates
  drawInk(ctx, strokes);
  return canvas.toDataURL('image/png').split(',')[1];
}

/** Paint strokes (from strokesIn) onto a picture whose units are the canvas's. */
export function drawInk(ctx: CanvasRenderingContext2D, strokes: ReturnType<typeof strokesIn>) {
  const page = getComputedStyle(document.body);
  const plain = page.fontFamily,
    hand = page.getPropertyValue('--hand');
  for (const s of strokes) {
    ctx.fillStyle = s.color;
    if (s.area) {
      ctx.globalAlpha = s.solid ? 1 : 0.16;
      ctx.fill(new Path2D(s.area));
      ctx.globalAlpha = 1;
    } // a filled shape's inside
    if (s.d) ctx.fill(new Path2D(s.d));
    if (s.text == null) continue;
    ctx.fillStyle = s.textColor ?? s.color;
    ctx.textAlign = s.centered ? 'center' : 'start'; // a shape's label is centered in it
    ctx.font = `500 ${s.size}px ${s.hand ? hand : plain}`; // text written with the Text tool
    s.text.split('\n').forEach((line, i) => ctx.fillText(line, s.at[0], s.at[1] + s.size * (0.95 + i * 1.25)));
  }
}

const INK_PAINT = [
  'fill',
  'fill-opacity',
  'stroke',
  'stroke-width',
  'opacity',
  'text-anchor',
  'font-family',
  'font-weight',
];
/** html-to-image copies an <svg> as it is, with computed styles only on its root, so the class rules that color a
 *  window's ink (and center a shape's label) don't reach the picture: write them on each part for the picture's
 *  sake, and give back what restores the parts as they were. */
function inlineInkStyles(el: HTMLElement) {
  const parts = [...el.querySelectorAll<SVGElement>('svg.ink-local *')];
  const before = parts.map(part => part.getAttribute('style'));
  const computed = parts.map(part => getComputedStyle(part)); // colors and fonts only: no layout is read
  parts.forEach((part, index) => {
    for (const property of INK_PAINT) part.style.setProperty(property, computed[index].getPropertyValue(property));
  });
  return () =>
    parts.forEach((part, index) => {
      const style = before[index];
      if (style == null) part.removeAttribute('style');
      else part.setAttribute('style', style);
    });
}
