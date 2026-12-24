// Text on the drawing: click to write (the Text tool); click your text again to change it. Double-click a shape to
// label it.
import { closestAt } from '../../lib/dom';
import { changed } from '../core/view';
import { eraseStrokes, recordStrokesAdded, startStrokeChange } from './inkactions';
import { placeAt } from './inkplace';
import { rowAt } from './inkrows';
import { unitsPerPx } from './inksel';
import { inkPlaced, paint, type Stroke, strokes } from './stroke';

const TEXT_PX: Record<number, number> = { 2: 14, 4: 18, 9: 28 }; // pen size -> font size on screen
const LABEL_PX = 18; // a new label's font size on screen
let editor: HTMLTextAreaElement | null = null;
/** Write at the press (or change the text under it), in this pen color and size; `closed` runs once the editor
 *  closes, written or not. */
export function writeAt(e: PointerEvent, color: string, size: number, closed?: () => void) {
  editor?.blur(); // finish the one being written
  const hit = closestAt<SVGTextElement>(e.clientX, e.clientY, '.ink-text');
  const old = hit && strokes.find(s => s.el === hit);
  const box = old?.el?.getBoundingClientRect();
  const at = box
    ? { clientX: box.left, clientY: box.top }
    : { clientX: e.clientX, clientY: e.clientY - (TEXT_PX[size] ?? 18) * 0.6 };
  const { host, pt, scale } = placeAt(at);
  const s: Stroke = old ?? {
    c: color,
    s: (TEXT_PX[size] ?? 18) * scale,
    sim: false,
    p: [pt(at).slice(0, 2)],
    t: '',
    host,
    h: host?.dataset.ink,
    ...rowAt(host, at),
  };
  const px = s.s / scale; // font size on screen now
  const ta = (editor = document.body.appendChild(document.createElement('textarea')));
  ta.className = `ink-editor ink-c-${s.c}${s.hand ? ' ink-hand' : ''}`;
  ta.value = s.t ?? '';
  ta.setAttribute('aria-label', 'Text on the drawing');
  ta.style.cssText = `left:${at.clientX}px;top:${at.clientY}px;font-size:${px}px${s.mid ? ';text-align:center' : ''}`;
  /** Grow the text box to fit what's typed. */
  const fitSize = () => {
    ta.style.height = 'auto';
    ta.style.height = `${ta.scrollHeight}px`;
    ta.style.width = '0'; // 'auto' would measure a textarea's default columns, not what's typed
    ta.style.width = `${Math.max(40, ta.scrollWidth + 4)}px`;
  };
  ta.oninput = fitSize;
  if (old?.el) old.el.style.visibility = 'hidden'; // the editor stands in for it
  ta.onkeydown = ev => {
    ev.stopPropagation(); // typing isn't a shortcut
    if (ev.key === 'Escape' || (ev.key === 'Enter' && !ev.shiftKey)) {
      ev.preventDefault();
      ta.blur();
    }
  };
  ta.onblur = () => {
    if (editor === ta) editor = null;
    ta.remove();
    const text = ta.value.replace(/\s+$/, '');
    if (old?.el) old.el.style.visibility = '';
    if (!text) {
      if (old) eraseStrokes(old);
      return closed?.();
    }
    const done = old && text !== old.t ? startStrokeChange([old]) : null;
    s.t = text;
    if (!old) {
      strokes.push(s);
      recordStrokesAdded(s);
    }
    paint(s);
    done?.();
    if (!old) inkPlaced([s]);
    changed();
    closed?.();
  };
  requestAnimationFrame(() => {
    fitSize();
    ta.focus();
  });
}
/** Is text being written right now? */
export const writing = () => !!editor;
/** Finish the text being written, if any. */
export const finishText = () => editor?.blur();

/** Write or change a shape's label, centered in it. One undoable change; an emptied label is taken off. */
export function labelShape(shape: Stroke) {
  editor?.blur();
  shape.fs ??= LABEL_PX * unitsPerPx(shape);
  const box = shape.el!.getBoundingClientRect(),
    centerX = box.left + box.width / 2,
    centerY = box.top + box.height / 2;
  const textarea = (editor = document.body.appendChild(document.createElement('textarea')));
  textarea.className = `ink-editor ink-c-${shape.c}${shape.hand ? ' ink-hand' : ''}`;
  textarea.value = shape.t ?? '';
  textarea.setAttribute('aria-label', 'Shape label');
  textarea.style.cssText = `font-size:${shape.fs / unitsPerPx(shape)}px;text-align:center`;
  const label = shape.el!.querySelector<SVGTextElement>('.ink-label');
  if (label) label.style.visibility = 'hidden'; // the editor stands in for it
  /** Grow the box to fit what's typed, kept centered on the shape. */
  const fitSize = () => {
    textarea.style.height = 'auto';
    textarea.style.width = '0'; // 'auto' would measure a textarea's default columns, not what's typed
    const width = Math.max(40, textarea.scrollWidth + 4),
      height = textarea.scrollHeight;
    Object.assign(textarea.style, {
      width: `${width}px`,
      height: `${height}px`,
      left: `${centerX - width / 2}px`,
      top: `${centerY - height / 2}px`,
    });
  };
  textarea.oninput = fitSize;
  textarea.onkeydown = event => {
    event.stopPropagation(); // typing isn't a shortcut
    if (event.key === 'Escape' || (event.key === 'Enter' && !event.shiftKey)) {
      event.preventDefault();
      textarea.blur();
    }
  };
  textarea.onblur = () => {
    if (editor === textarea) editor = null;
    textarea.remove();
    if (label) label.style.visibility = '';
    const text = textarea.value.trim() || undefined;
    if (text === shape.t) return;
    const done = startStrokeChange([shape]);
    shape.t = text;
    paint(shape);
    done();
    changed();
  };
  requestAnimationFrame(() => {
    fitSize();
    textarea.focus();
    textarea.select();
  });
}
