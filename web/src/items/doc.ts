// Docs: Markdown windows on the canvas. Rendered like a reply (headings, lists, code blocks with copy and pin,
// Mermaid diagrams, GitHub callouts); the pencil or a double-click (unless turned off in Settings) edits the source, Ctrl/Cmd+Enter or Esc shows
// it again (with Vim motions on: :q). The source is edited in the same editor as files (lib/codeedit.ts, loaded on
// first edit), kept as you type. S or the toolbar's Scratchpad makes one in view; Claude makes and edits them with
// canvas_create / canvas_update (kind "doc").

import { hidden, items, onGone, type Rect, savedRect } from '../canvas/core/items';
import { W } from '../canvas/core/placegeom';
import { centerOn, spotBeside } from '../canvas/core/placement';
import { referable } from '../canvas/core/refs';
import { creatable } from '../canvas/core/tools';
import { changed } from '../canvas/core/view';
import { makeWindow, removeButton, winTitle } from '../canvas/core/window';
import type { Editor } from '../lib/codeedit';
import { $, button, headline, ICON, iconButton, LUCIDE, make, pressed, toast, truncate, uuid } from '../lib/dom';
import { enhance, md } from '../lib/markdown';
import { onPrefs, prefs, setPrefs } from '../lib/prefs';
import { segmented } from '../lib/select';
import { each, persist } from '../lib/store';
import { onTheme } from '../lib/theme';
import { tickTask } from './doctasks';

/** A Markdown text's first heading, cut short: the name an untitled scratchpad takes. */
const headingOf = (t: string) => /^#{1,3}\s+(.+)$/m.exec(t)?.[1].trim().slice(0, 60);
interface Saved {
  id: string;
  title: string;
  text: string;
  rect: Rect;
}
export const MAX = 20_000; // characters kept per doc (the whole layout shares localStorage's ~5 MB)

// before any window: the tab's glyph is this icon
referable('doc', {
  icon: '▦',
  name: 'scratchpad',
  // an untitled one goes by its text, as its tab will once it has a heading
  label: el => {
    const title = winTitle(el);
    return title && title !== 'Scratchpad' ? title : headline(el.dataset.src ?? '') || title;
  },
  copy: el => el.dataset.src ?? '',
  content: (el, label) => ({ text: `Markdown note "${label}" from my canvas:\n\n${el.dataset.src ?? ''}` }),
});

const shown = new WeakMap<HTMLElement, string>(); // the source each doc's view was last drawn from
const editors = new Map<HTMLElement, Editor>(); // the docs being edited, and their editors
// each doc's press-outside listener, so a doc deleted mid-edit can take it off the document too
const pressAway = new WeakMap<HTMLElement, (event: PointerEvent) => void>();
// watches each doc's body, not its window: a collapsed doc's tab is on screen while its body isn't drawn. A doc in a
// collapsed group is only invisible (it keeps its size and scroll), which the observer still counts as on screen, so
// it's skipped and looked at again when the group opens.
const visibleDocs = new IntersectionObserver(entries => {
  for (const entry of entries) {
    const doc = entry.target.closest<HTMLElement>('.mdoc');
    if (entry.isIntersecting && doc?.isConnected && !hidden(doc) && !shown.has(doc)) render(doc);
  }
});
const bodyOf = (doc: HTMLElement) => doc.querySelector('.mdoc-b');
/** A doc's group opened: watching its body afresh reports at once whether it's on screen now. */
const groupOpened = new MutationObserver(records => {
  for (const record of records) {
    const doc = record.target as HTMLElement,
      body = bodyOf(doc);
    if (!doc.isConnected || hidden(doc) || shown.has(doc) || !body) continue; // gone docs stay unwatched
    visibleDocs.unobserve(body);
    visibleDocs.observe(body);
  }
});
onPrefs(p => {
  for (const ed of editors.values()) ed.setVim(p.vim === 'on');
  // the empty state's hint names the ways in, which the double-click setting changes
  for (const el of items('doc')) if (shown.has(el) && !el.dataset.src?.trim()) render(el);
});
onGone(el => {
  const body = bodyOf(el);
  if (body) visibleDocs.unobserve(body);
  editors.get(el)?.destroy();
  editors.delete(el);
  const away = pressAway.get(el);
  if (away) document.removeEventListener('pointerdown', away, true);
}); // deleted while editing, for good

/** Show the source rendered. The content sits inside the scroller so a redraw keeps the ink layer next to it. */
function render(el: HTMLElement) {
  if (editors.has(el)) {
    shown.delete(el); // redraw in the current theme when the preview is shown again
    return;
  }
  visibleDocs.unobserve(bodyOf(el)!);
  const out = el.querySelector<HTMLElement>('.mdoc-md')!,
    src = el.dataset.src ?? '';
  if (src.trim()) {
    out.innerHTML = md(src);
    enhance(out);
    // a scratchpad's to-dos tick in place (markdown.ts renders every task box disabled, read-only elsewhere)
    for (const box of out.querySelectorAll<HTMLInputElement>('li > input[type=checkbox]')) box.disabled = false;
  } else out.replaceChildren(emptyState());
  shown.set(el, src);
}

// what an empty scratchpad offers to start from: each opens the editor with it written in
const STARTERS: [label: string, text: string][] = [
  ['Plan', '# Plan\n\nGoal: \n\n- [ ] First step\n- [ ] Next\n- [ ] Done when\n\n## Open questions\n\n- \n'],
  ['Notes', '# Notes\n\n- \n- \n\n> [!NOTE]\n> Worth remembering: \n'],
  [
    'Diagram',
    '```mermaid\nflowchart LR\n  req[Request] --> auth{Signed in?}\n  auth -- yes --> handler[Handler] --> res[Response]\n  auth -- no --> login[Sign-in page]\n```\n',
  ],
  ['Table', '| Option | Pros | Cons |\n| --- | --- | --- |\n|  |  |  |\n|  |  |  |\n'],
];
/** What an empty scratchpad shows: what it is, a way in (and a few starters), and the Vim setting, which matters most
 *  where you write. The buttons ask the window to open its editor (`scratch-start`, handled in docWindow). */
function emptyState() {
  const box = make('div', 'mdoc-empty'),
    icon = make('span', 'mdoc-empty-icon');
  icon.innerHTML = LUCIDE.pencil;
  const start = (text: string) => (event: Event) =>
    event.target?.dispatchEvent(new CustomEvent('scratch-start', { bubbles: true, detail: text }));
  const write = button('Start writing', 'mdoc-empty-go', () => {});
  write.onclick = start('');
  const starters = make('div', 'mdoc-empty-starters');
  for (const [label, text] of STARTERS) {
    const chip = button(label, 'mdoc-empty-chip', () => {});
    chip.onclick = start(text);
    starters.append(chip);
  }
  const vim = prefs().vim === 'on',
    toggle = button(vim ? 'Turn off' : 'Turn on', 'link', () => void setPrefs({ vim: vim ? 'off' : 'on' }));
  box.append(
    icon,
    make('p', 'mdoc-empty-title', 'Empty scratchpad'),
    make('p', 'mdoc-empty-hint', 'Markdown with code, diagrams and callouts'),
    write,
    make(
      'p',
      'mdoc-empty-tip',
      prefs().scratchpadDblclick === 'off' ? 'or start from' : 'or double-click anywhere, or start from',
    ),
    starters,
  );
  box.appendChild(make('p', 'mdoc-empty-vim', `Vim motions ${vim ? 'on' : 'off'} · `)).append(toggle);
  return box;
}

/** Change a scratchpad's text: named after its first heading while untitled, redrawn only when it changed. */
function setSrc(el: HTMLElement, text: string) {
  el.dataset.src = truncate(text, MAX);
  const t = el.querySelector('.win-h .t'),
    h = headingOf(text);
  if (t && h && t.textContent === 'Scratchpad') t.textContent = h; // untitled: named after its first heading (a rename wins)
  if (shown.has(el) && !editors.has(el) && shown.get(el) !== el.dataset.src) render(el); // unchanged: no Mermaid rerun
  changed();
}
/** Claude's text: refused whole rather than cut short, so it hears why. */
function checked(a: Record<string, any>) {
  const text = String(a.text ?? '');
  if (text.length > MAX)
    throw new Error(
      `A scratchpad holds at most ${MAX.toLocaleString()} characters; this is ${text.length.toLocaleString()}. Split it or shorten it.`,
    );
  return text;
}

/** A scratchpad: a Markdown window, rendered like a reply and edited in place. */
export function docWindow(o: { id?: string; title?: string; text?: string; rect?: Rect; edit?: boolean } = {}) {
  const id = o.id ?? uuid();
  const view = make('div', 'mdoc-b'),
    out = make('div', 'md mdoc-md'),
    box = make('div', 'pvnode-ed mdoc-ed');
  const pencil = iconButton(ICON.pencil, 'Edit (double-click the text too)', () => toggle());
  const { el, body } = makeWindow({
    kind: 'doc',
    cls: 'mdoc',
    title: o.title ?? 'Scratchpad',
    minW: 220,
    minH: 140,
    rect: o.rect ?? spotBeside(null, W.M, 368),
    actions: [pencil, removeButton('Remove from canvas')],
  });
  el.dataset.id = id;
  view.dataset.ink = `m:${id}`; // drawing on it scrolls with the text
  view.append(out);
  box.hidden = true;
  body.append(view, box);
  let opening = false;
  // a press anywhere outside the window ends the edit (the pencil and the tab are inside, so they don't); a press,
  // not focus leaving, since a fresh window can lose focus once while it opens
  const away = (e: PointerEvent) => {
    if (!el.contains(e.target as Node)) void toggle(false);
  };
  pressAway.set(el, away);
  const toggle = async (edit = !editors.has(el)) => {
    const ed = editors.get(el);
    if (!edit) {
      if (!ed) return;
      const text = ed.text();
      editors.delete(el);
      document.removeEventListener('pointerdown', away, true);
      ed.destroy();
      box.hidden = true;
      view.hidden = false;
      pressed(pencil, false);
      setSrc(el, text);
      if (!shown.has(el)) render(el);
      return;
    }
    if (ed || opening) return;
    opening = true;
    try {
      const { codeEditor } = await import('../lib/codeedit');
      const made = await codeEditor(box, {
        path: 'scratchpad.md',
        text: el.dataset.src ?? '',
        vim: prefs().vim === 'on',
        leave: true,
        wrap: true,
        max: MAX,
        label: 'Markdown source',
        hint: '# Markdown\n\nLists, code blocks, ```mermaid diagrams, > [!NOTE] callouts…',
        save: async () => {
          setSrc(el, made.text());
          return true;
        },
        quit: () => void toggle(false),
        change: text => {
          el.dataset.src = truncate(text, MAX);
          changed();
        }, // the draft is saved as you type (drawn when you leave)
      });
      if (!el.isConnected) return made.destroy(); // removed while it loaded
      editors.set(el, made);
      box.hidden = false;
      view.hidden = true;
      pressed(pencil, true);
      document.addEventListener('pointerdown', away, true);
      made.focus();
    } catch (e) {
      toast(`Couldn't open the editor: ${(e as Error).message}`);
    } finally {
      opening = false;
    }
  };
  view.addEventListener('scratch-start', e => {
    const text = (e as CustomEvent<string>).detail;
    // drawn when the editor closes: Mermaid measuring labels in the view the editor is about to hide draws them at 0px
    shown.delete(el);
    if (text) setSrc(el, text);
    void toggle(true);
  });
  view.addEventListener('change', e => {
    const box = e.target as HTMLInputElement;
    if (box.type !== 'checkbox') return;
    const boxes = [...view.querySelectorAll('.mdoc-md li > input[type=checkbox]')];
    el.dataset.src = tickTask(el.dataset.src ?? '', boxes.indexOf(box), box.checked);
    shown.set(el, el.dataset.src); // the view already shows it: no redraw, so diagrams aren't rerun
    changed();
  });
  view.addEventListener('dblclick', e => {
    if (prefs().scratchpadDblclick === 'off') return;
    if (!(e.target as Element).closest('a, button, input, .codeblock, .mermaid')) toggle(true);
  }); // a diagram's click zooms
  box.addEventListener('keydown', e => e.stopPropagation()); // typing isn't a canvas shortcut
  box.addEventListener('focusout', e => {
    // leaving keeps what you wrote, and names an untitled doc
    const ed = editors.get(el);
    if (ed && !box.contains(e.relatedTarget as Node)) setSrc(el, ed.text());
  });
  setSrc(el, o.text ?? '');
  visibleDocs.observe(view);
  groupOpened.observe(el, { attributeFilter: ['data-hidden-in'] });
  if (o.edit) {
    centerOn(el);
    toggle(true);
  }
  return el;
}

// Mermaid draws in the theme's colors. ponytail: redraws whole docs, and relies on diagram.ts's onTheme (registered
// first) re-initialising Mermaid before these run; redraw only the diagrams if docs get big or many.
onTheme(() =>
  items('doc')
    .filter(doc => shown.has(doc))
    .forEach(render),
);

// the Settings panel's control
const dblSel = $<HTMLSelectElement>('#scratchpad-dblclick');
dblSel.replaceChildren(
  ...(
    [
      ['edit', 'Edits it'],
      ['off', 'Does nothing'],
    ] as const
  ).map(([value, textContent]) => Object.assign(document.createElement('option'), { value, textContent })),
);
dblSel.onchange = () => setPrefs({ scratchpadDblclick: dblSel.value === 'off' ? 'off' : 'edit' });
segmented(dblSel);
const syncDblPick = () => {
  dblSel.value = prefs().scratchpadDblclick;
};
onPrefs(syncDblPick);
syncDblPick();

creatable('doc', {
  size: () => ({ w: W.M, h: 368 }),
  create: (a, r) => docWindow({ text: checked(a), title: a.title == null ? undefined : String(a.title), rect: r }), // untitled: setSrc names it from its heading
  update: (el, a) => {
    const text = checked(a);
    editors.get(el)?.setText(text); // being edited: Claude's text replaces the draft in the editor too, so leaving edit keeps it
    setSrc(el, text);
  },
});
persist(
  'docs',
  () =>
    items('doc').map(
      (el): Saved => ({ id: el.dataset.id!, title: winTitle(el), text: el.dataset.src ?? '', rect: savedRect(el) }),
    ),
  (list: Saved[]) => each(list, d => docWindow(d)),
);
