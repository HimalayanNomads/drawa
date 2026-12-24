// A picture of part of the canvas for an agent (canvas_draw's result, canvas_look): the drawings and arrows as they
// look, and windows as titled outlines. ponytail: a window's inside isn't drawn (rendering several is slow, and
// canvas_read shows one); draw each with snapshot() if agents need them all in one picture.
import { inTheme, type Mode } from '../../lib/theme';
import { linkPaths } from '../graph/links';
import { type Box, strokesIn } from '../ink/inksel';
import { liveRect, placed } from './items';
import { drawInk } from './snapshot';
import { titleOf } from './window';

const MARGIN = 24; // canvas units around what was asked for
const MAX_SIDE = 1200; // pixels: bigger costs the agent more and shows it no more
const MAX_ZOOM = 2; // a small drawing is enlarged this much at most

/** PNG (base64) of this part of the canvas, as it looks now or in a theme. */
export const pictureOf = (box: Box, theme?: Mode): string => (theme ? inTheme(theme, () => draw(box)) : draw(box));
/** Draw the picture, in one go. */
function draw(box: Box): string {
  const area = { x: box.x - MARGIN, y: box.y - MARGIN, w: box.w + 2 * MARGIN, h: box.h + 2 * MARGIN };
  const zoom = Math.min(MAX_ZOOM, MAX_SIDE / Math.max(area.w, area.h));
  const canvas = document.createElement('canvas');
  canvas.width = Math.max(1, Math.round(area.w * zoom));
  canvas.height = Math.max(1, Math.round(area.h * zoom));
  const context = canvas.getContext('2d')!,
    stage = getComputedStyle(document.getElementById('stage')!),
    page = getComputedStyle(document.body);
  context.fillStyle = stage.backgroundColor;
  context.fillRect(0, 0, canvas.width, canvas.height);
  context.scale(zoom, zoom);
  context.translate(-area.x, -area.y);
  const font = `500 14px ${page.fontFamily}`;
  const windows = placed().map(item => ({ item, at: liveRect(item) })); // read first, then draw
  for (const { item, at } of windows) {
    if (at.x > area.x + area.w || at.x + at.w < area.x || at.y > area.y + area.h || at.y + at.h < area.y) continue;
    context.save();
    context.beginPath();
    context.rect(at.x, at.y, at.w, at.h);
    context.strokeStyle = context.fillStyle = page.color;
    context.globalAlpha = 0.05;
    context.fill();
    context.globalAlpha = 0.5;
    context.stroke();
    context.clip();
    context.font = font;
    context.fillText(`${item.dataset.kind}: ${titleOf(item)}`, at.x + 8, at.y + 19);
    context.restore();
  }
  context.font = font;
  for (const arrow of linkPaths()) {
    context.strokeStyle = context.fillStyle = arrow.color;
    context.lineWidth = 2;
    context.stroke(new Path2D(arrow.line));
    context.fill(new Path2D(arrow.head));
    context.textAlign = 'center';
    if (arrow.label) context.fillText(arrow.label, arrow.x, arrow.y);
  }
  drawInk(context, strokesIn(area));
  return canvas.toDataURL('image/png').split(',')[1];
}
