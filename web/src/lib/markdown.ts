// biome-ignore-all assist/source/organizeImports: import order here is evaluation order, which sets registration order (see CLAUDE.md)
// Markdown -> sanitized HTML, then code highlighting and whatever registered with onRendered (diagrams).
import { marked } from 'marked';
import DOMPurify from 'dompurify';
import type { HLJSApi } from 'highlight.js';
import { copyButton, make, ICON } from './dom';

// Replies, files and GitHub bodies are untrusted: no forms or embeds (inputs only as task lists' inert boxes), no inline styles, and pictures only from here
// or GitHub (a remote picture would tell its host when you read it). highlight.js and Mermaid run after this, on classes.
const MEDIA_OK = /^(data:|blob:|https:\/\/(github\.com|([\w-]+\.)*githubusercontent\.com)\/)/i;
/** May an image or video load from this URL? Data and blob URLs, and this server's own. */
const mediaOk = (u: string) => {
  try {
    return MEDIA_OK.test(u) || new URL(u, location.href).origin === location.origin;
  } catch {
    return false;
  }
};
// The SVG attributes that can load something (tried them all in Chromium; a cursor loads once you point at it). CSS has
// many ways to name a picture there (url(), image-set(), either written with escapes), so only what can't is let through.
const LOADS = /^(fill|stroke|filter|mask|clip-path|marker.*|cursor)$/;
const CSS_OK =
  /^(rgba?|hsla?|hwb|lab|lch|oklab|oklch|color|color-mix|light-dark|var|calc|min|max|clamp|blur|brightness|contrast|drop-shadow|grayscale|hue-rotate|invert|opacity|saturate|sepia|circle|ellipse|inset|polygon|path)?$/i;
/** Does one of those load nothing? A url() may only name a part of the same drawing. */
const cssOk = (value: string) =>
  !value.includes('\\') &&
  [...value.matchAll(/([\w-]*)\s*\(\s*(["']?#)?/g)].every(
    ([, name, own]) => CSS_OK.test(name) || (/^url$/i.test(name) && own),
  );
DOMPurify.addHook('afterSanitizeAttributes', n => {
  if (n.tagName === 'INPUT') {
    n.setAttribute('type', 'checkbox');
    n.setAttribute('disabled', '');
  } // only task lists' boxes
  n.removeAttribute('srcset'); // one more address to check: not worth it
  for (const a of ['src', 'poster']) {
    const v = n.getAttribute(a);
    if (v != null && !mediaOk(v)) n.removeAttribute(a);
  } // the alt text stays
  if (n instanceof SVGElement)
    // an SVG picture's address (a link only loads when it's clicked), or a paint, mask or filter from elsewhere
    for (const { name, value } of [...n.attributes])
      if (/^(xlink:)?href$/.test(name) ? n.tagName !== 'a' && !mediaOk(value) : LOADS.test(name) && !cssOk(value))
        n.removeAttribute(name);
});
const PURIFY = {
  FORBID_TAGS: ['form', 'button', 'textarea', 'select', 'style', 'iframe', 'object', 'embed'],
  FORBID_ATTR: ['style', 'background'] /* a table's background is a picture that loads by itself */,
};
/** Markdown to sanitized HTML. Insert it, then call enhance() for highlighting and diagrams. */
export const md = (text: string) => DOMPurify.sanitize(marked.parse(text, { async: false }), PURIFY);

// Features that turn parts of rendered markdown into something else (diagrams) register here: lib can't import them.
const renderers: ((el: HTMLElement) => unknown)[] = [];
/** Run `f` on every enhanced markdown element, before code blocks get their tools (so it may replace them). */
export const onRendered = (f: (el: HTMLElement) => unknown) => renderers.push(f);

// highlight.js is big: loaded on the first code block, not at startup
let hl: Promise<HLJSApi> | undefined;
/** highlight.js with its common languages, loaded on first use. */
export const highlighter = () => (hl ??= import('highlight.js/lib/common').then(m => m.default));

/** Run after inserting md() output: diagrams first (they replace their code blocks), then highlight the rest.
 *  Not in the page yet (older messages built off-page)? Marked, and done when it's shown (see enhanceMarked). */
export function enhance(el: HTMLElement) {
  if (!el.isConnected) {
    el.dataset.enhance = '';
    return;
  } // diagrams can't be measured off-page
  for (const f of renderers) f(el);
  callouts(el);
  // code blocks get a copy button (in a wrapper, so it stays put when the code scrolls sideways)
  for (const pre of el.querySelectorAll<HTMLElement>('pre:has(> code)')) {
    if (pre.parentElement?.classList.contains('codeblock')) continue;
    const box = document.createElement('div');
    box.className = 'codeblock';
    pre.replaceWith(box);
    const tools = make('div', 'cbtools'),
      pull = make('button', 'icon pullbtn');
    pull.title = 'Drag onto the canvas (or click to pin it beside this window)';
    pull.setAttribute('aria-label', 'Pin this code to the canvas');
    pull.innerHTML = ICON.grip;
    tools.append(
      pull,
      copyButton(() => pre.textContent ?? '', 'Copy code'),
    );
    box.append(pre, tools);
  }
  const codes = el.querySelectorAll<HTMLElement>('pre code');
  if (codes.length) highlighter().then(h => codes.forEach(c => c.isConnected && h.highlightElement(c)));
}

/** GitHub's alerts: a quote starting with [!NOTE], [!TIP], [!IMPORTANT], [!WARNING] or [!CAUTION] becomes a labeled box. */
function callouts(el: HTMLElement) {
  for (const q of el.querySelectorAll<HTMLElement>('blockquote:not([data-callout])')) {
    const p = q.firstElementChild,
      m = p?.tagName === 'P' ? /^\s*\[!(NOTE|TIP|IMPORTANT|WARNING|CAUTION)\]\s*/i.exec(p.textContent ?? '') : null;
    const t = p?.firstChild; // the marker, as plain text leading the first line (a bold "[!NOTE]" isn't one)
    if (!m || !p || t?.nodeType !== 3 || !/^\s*\[!/.test(t.textContent ?? '')) continue;
    const kind = m[1].toLowerCase();
    q.dataset.callout = kind;
    t.textContent = (t.textContent ?? '').replace(/^\s*\[![a-z]+\]\s*/i, ''); // it can be followed by more text on the line
    if (!p.textContent?.trim()) p.remove();
    q.prepend(make('p', 'callout-t', kind[0].toUpperCase() + kind.slice(1)));
  }
}

/** Enhance everything under `root` that was deferred while off-page. */
export function enhanceMarked(root: HTMLElement) {
  for (const el of root.querySelectorAll<HTMLElement>('[data-enhance]')) {
    delete el.dataset.enhance;
    enhance(el);
  }
}
