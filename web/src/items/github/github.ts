// biome-ignore-all assist/source/organizeImports: import order here is evaluation order, which sets registration order (see CLAUDE.md)
// The GitHub window: pull requests, issues and workflow runs of this repo (through the `gh` CLI), searchable, and one
// pull request or issue in detail (ghpr.ts, ghissue.ts; runs and checks in ghruns.ts). Anything here can go to Claude
// (see gh.ts), and every write asks first (publish() in gh.ts). One per canvas, like Git; with repos in the project's
// subfolders it shows one of them at a time, picked at the top of its lists.
import { make, ICON, iconButton, button, ping, ago, pressed, project, spinWhile } from '../../lib/dom';
import { api, q } from '../../lib/api';
import { md, enhance } from '../../lib/markdown';
import { enhance as enhanceSelect } from '../../lib/select';
import { persist } from '../../lib/store';
import { items, savedRect, type Rect } from '../../canvas/core/items';
import { W } from '../../canvas/core/placegeom';
import { centerOn, spotBeside } from '../../canvas/core/placement';
import { changed } from '../../canvas/core/view';
import { makeWindow } from '../../canvas/core/window';
import { forget } from '../../canvas/graph/graph';
import { referable } from '../../canvas/core/refs';
import {
  tallyChecks,
  checksDot,
  reviewWord,
  stateOf,
  REVIEW,
  publish,
  ghGet,
  type Pr,
  type Issue,
  type PrRow,
  type IssueRow,
  type Note,
  type Run,
} from './gh';
import { prDetail } from './ghpr';
import { issueDetail, newIssue } from './ghissue';
import { runList } from './ghruns';
import { definable, showRefs } from '../../panels/defs';

export const GH_ICON =
  '<svg viewBox="0 0 24 24"><circle cx="6.5" cy="6" r="2.5"/><circle cx="17.5" cy="18" r="2.5"/><path d="M6.5 8.5v12"/><path d="M17.5 15.5v-6a3 3 0 0 0-3-3H12"/><path d="M14 4.5l-2 2 2 2"/></svg>';
const REFRESH = ICON.reload;

type Tab = 'pr' | 'issue' | 'runs';
/** What the window shows. q and filter narrow the lists (GitHub search syntax; mine / review / assigned). repo: which
 *  repository ('' or none: the project's own; else a nested repo's folder, as the Git window names it). */
export interface View {
  tab: Tab;
  state: string;
  n?: number;
  sub?: 'conv' | 'files' | 'checks';
  q?: string;
  filter?: string;
  repo?: string;
}
export let win:
  | {
      el: HTMLElement;
      body: HTMLElement;
      meta: HTMLElement;
      view: View;
      seen?: Pr | Issue | (PrRow | IssueRow | Run)[];
      failed?: boolean;
      more: number;
      repos: Promise<string[]>;
      list: string[]; // the repos it can show, asked when it opens
      refresh?: HTMLElement; // its refresh button, one for every redraw of the bar, so a spin under way carries on
    }
  | undefined;

/** A repo's name in the picker: its folder, or the project's name for its own. */
const repoLabel = (dir: string) => dir || project.name;

/** Open (or bring into view) the GitHub window, optionally at a repo, a pull request or issue (and one of its tabs). */
export function openGitHub(
  at?: { tab?: 'pr' | 'issue'; n?: number; sub?: View['sub']; repo?: string },
  r?: Rect,
  saved?: View,
) {
  if (!win) {
    const { el, head, body } = makeWindow({
      kind: 'github',
      cls: 'ghnode',
      title: 'GitHub',
      minW: 320,
      minH: 240,
      rect: r ?? spotBeside(items('git')[0], W.L, 608),
      actions: [
        iconButton(
          ICON.x,
          'Close',
          () => {
            forget(el);
            el.remove();
            win = undefined;
            changed();
          },
          'closebtn',
        ),
      ],
    });
    el.dataset.id = 'github';
    body.classList.add('ghbody');
    definable(body, showRefs); // a pull request's diff: click a name for where it's used
    const meta = make('span', 'm');
    head.querySelector('.t')!.after(meta);
    win = {
      el,
      body,
      meta,
      view: saved ?? { tab: 'pr', state: 'open' },
      more: 0,
      repos: api<string[]>('git/repos').catch(() => []),
      list: [],
    };
    if (!r) centerOn(el);
  } else {
    centerOn(win.el);
    ping(win.el);
  }
  // another repo: its lists from the top (a search or a number of the old one means nothing there)
  if (at?.repo !== undefined && at.repo !== (win.view.repo ?? ''))
    win.view = { tab: win.view.tab, state: 'open', repo: at.repo };
  if (at?.tab) win.view = { ...win.view, tab: at.tab, n: at.n, sub: at.sub ?? 'conv' };
  showView();
  changed();
}

/** Draw the window's current view: the repo picker and tabs, then the list or the pull request or issue. */
export async function showView() {
  const w = win!,
    v = w.view;
  w.list = await w.repos;
  if (win !== w || w.view !== v) return; // moved on meanwhile: that showView() draws
  // a repo that's gone (or none chosen while the project's own folder isn't one): the first there is
  if (w.list.length && !w.list.includes(v.repo ?? '')) w.view = { tab: v.tab, state: 'open', repo: w.list[0] };
  const many = w.list.length > 1 || !!w.view.repo;
  w.meta.textContent = many
    ? repoLabel(w.view.repo ?? '')
        .split('/')
        .pop()!
    : '';
  w.meta.title = many ? `Showing ${repoLabel(w.view.repo ?? '')}` : '';
  w.seen = undefined;
  w.failed = false;
  if (w.view.n) return w.view.tab === 'pr' ? prDetail(w.view.n) : issueDetail(w.view.n);
  if (w.view.tab === 'runs') return runList();
  listView();
}
/** Move the window to another view. A new view object: loads still running for the old one see it and stop. */
export const goTo = (v: Partial<View>) => {
  win!.view = { ...win!.view, ...v };
  win!.more = 0;
  showView();
  changed();
};
/** Show an error in place of what was loading. */
export const showError = (box: HTMLElement, e: unknown) =>
  box.replaceChildren(make('p', 'ghnote bad', (e as Error).message));
/** Is this still what the window shows? (A slow load mustn't draw over where you went meanwhile.) */
export const stillShown = (w: typeof win, v: View) => win === w && w!.view === v;

/** Load one pull request or issue into the window: undefined when it failed (the error is shown) or you moved on. */
export async function loadItem<T extends Pr | Issue>(what: string, get: () => Promise<T>) {
  const w = win!,
    v = w.view;
  w.body.replaceChildren(make('p', 'ghnote', `Loading ${what}…`));
  let x: T;
  try {
    x = await get();
  } catch (e) {
    if (!stillShown(w, v)) return;
    // not a dead end: back to the list, or try again (a rate limit, a gh login); a reload opens the list, not this
    w.failed = true;
    const top = make('div', 'ghhead');
    top.append(button(`← All ${v.tab === 'pr' ? 'pull requests' : 'issues'}`, 'ghback', () => goTo({ n: undefined })));
    const again = make('div', 'ghacts');
    again.append(button('Retry', '', showView));
    w.body.replaceChildren(top, make('p', 'ghnote bad', `Couldn't load ${what}: ${(e as Error).message}`), again);
    changed();
    return;
  }
  if (!stillShown(w, v)) return;
  w.seen = x;
  return x;
}
export const SHOWN = 50; // a page of a list; the server sends one more when there are more
const CAP = 500; // the server's most; past it, a narrower search

/* ---------- lists ---------- */
const STATES: Record<Tab, string[]> = {
  pr: ['open', 'merged', 'closed', 'all'],
  issue: ['open', 'closed', 'all'],
  runs: [],
};
const FILTERS: Record<Tab, [string, string][]> = {
  pr: [
    ['mine', 'Mine'],
    ['review', 'Review requested'],
    ['assigned', 'Assigned to me'],
  ],
  issue: [
    ['mine', 'Mine'],
    ['assigned', 'Assigned to me'],
  ],
  runs: [],
};

/** The top bar every list shares: Pull requests / Issues / Actions, then `extra` (a state menu), then Refresh. */
export function topBar(...extra: HTMLElement[]) {
  const v = win!.view,
    bar = make('div', 'ghbar'),
    tabs = make('span', 'ghkinds');
  for (const [tab, label] of [
    ['pr', 'Pull requests'],
    ['issue', 'Issues'],
    ['runs', 'Actions'],
  ] as const) {
    const b = button(label, '', () => goTo({ tab, state: 'open', n: undefined, filter: undefined, q: undefined }));
    pressed(b, v.tab === tab);
    tabs.append(b);
  }
  bar.append(...repoPicker(), tabs, make('span', 'spacer'), ...extra, refreshButton());
  return bar;
}

/** The window's refresh button: its icon spins until the view is drawn again. */
function refreshButton() {
  const githubWindow = win!;
  githubWindow.refresh ??= iconButton(REFRESH, 'Refresh', () => spinWhile(githubWindow.refresh!, refreshAll()));
  return githubWindow.refresh;
}

/** Refresh asks again which repos there are too (one cloned meanwhile). */
function refreshAll() {
  win!.repos = api<string[]>('git/repos').catch(() => win?.list ?? []);
  return showView();
}

/** Which repo: a line of its own over the tabs, while there's more than one. */
function repoPicker() {
  const w = win!;
  if (w.list.length < 2) return [];
  const line = make('label', 'ghrepo'),
    sel = make('select');
  sel.setAttribute('aria-label', 'Repository');
  for (const dir of w.list) sel.append(new Option(repoLabel(dir), dir, false, dir === (w.view.repo ?? '')));
  sel.onchange = () => goTo({ state: 'open', n: undefined, q: undefined, filter: undefined, repo: sel.value });
  line.append(make('span', '', 'Repository'), sel);
  enhanceSelect(sel);
  return [line];
}

/** Rows of a list, and Load more under them while there are more (up to CAP). */
export async function pagedRows<T>(
  rows: HTMLElement,
  get: (limit: number) => Promise<T[]>,
  draw: (r: T) => HTMLElement,
  none: string,
) {
  const w = win!,
    v = w.view,
    limit = SHOWN + w.more;
  if (!rows.childElementCount) rows.replaceChildren(make('p', 'ghnote', 'Loading…')); // a reload keeps its rows (and the scroll) until the new ones are in
  try {
    const data = await get(limit);
    if (!stillShown(w, v)) return;
    const shown = data.slice(0, limit);
    w.seen = shown as typeof w.seen;
    const more = data.length > limit;
    const next = button('Load more', 'ghmore', () => {
      next.disabled = true;
      next.textContent = 'Loading…';
      w.more += SHOWN;
      pagedRows(rows, get, draw, none);
    });
    rows.replaceChildren(
      ...shown.map(draw),
      ...(data.length ? [] : [make('p', 'ghnote', none)]),
      ...(more && limit < CAP ? [next] : []),
      ...(more && limit >= CAP
        ? [make('p', 'ghnote', `Showing the latest ${limit}. Narrow the search for older ones.`)]
        : []),
    );
  } catch (e) {
    if (stillShown(w, v)) showError(rows, e);
  }
}

/** The list view: pull requests or issues, filtered by state and searchable. */
function listView() {
  const w = win!,
    v = w.view,
    rows = make('div', 'ghlist');
  const sel = make('select');
  sel.setAttribute('aria-label', 'Show');
  for (const s of STATES[v.tab]) sel.append(new Option(s[0].toUpperCase() + s.slice(1), s, false, s === v.state));
  sel.onchange = () => goTo({ state: sel.value });
  w.body.replaceChildren(topBar(sel), finder(v), rows);
  enhanceSelect(sel);
  const kind = v.tab === 'pr' ? 'pull requests' : 'issues';
  pagedRows(
    rows,
    limit =>
      ghGet<(PrRow | IssueRow)[]>(
        `gh/${v.tab === 'pr' ? 'prs' : 'issues'}?state=${v.state}&q=${q(v.q ?? '')}&filter=${v.filter ?? ''}&limit=${limit}`,
      ),
    listRow,
    `No ${v.state === 'all' ? '' : `${v.state} `}${kind}${v.q || v.filter ? ' match' : ''}.`,
  );
}

/** The search box (GitHub search syntax: author:x label:bug text) and the quick filters, over a list. */
function finder(v: View) {
  const box = make('form', 'ghfind'),
    input = make('input'),
    chips = make('div', 'row');
  Object.assign(input, { type: 'search', value: v.q ?? '', placeholder: 'Search: author:x label:bug text' });
  input.setAttribute('aria-label', `Search ${v.tab === 'pr' ? 'pull requests' : 'issues'} (GitHub search syntax)`);
  input.addEventListener('keydown', e => e.stopPropagation());
  box.onsubmit = e => {
    e.preventDefault();
    goTo({ q: input.value.trim() || undefined });
  };
  for (const [f, label] of FILTERS[v.tab]) {
    const b = button(label, '', () => goTo({ filter: v.filter === f ? undefined : f }));
    b.type = 'button';
    pressed(b, v.filter === f);
    chips.append(b);
  }
  if (v.tab === 'issue')
    chips.append(make('span', 'spacer'), Object.assign(button('New issue', 'primary', newIssue), { type: 'button' }));
  box.append(input, chips);
  return box;
}

/** One pull request or issue in the list: number, title, state, checks and when it changed. */
function listRow(r: PrRow | IssueRow) {
  const b = make('button', 'ghrow'),
    top = make('span', 'ghrow-t'),
    sub = make('span', 'ghrow-m');
  b.dataset.state = stateOf(r as PrRow);
  const checks = 'checks' in r ? tallyChecks(r.checks) : null;
  top.append(make('span', 'ghn', `#${r.number}`), make('span', 'ghti', r.title));
  if (checks?.state)
    top.append(
      Object.assign(checksDot(checks.state), {
        title: `Checks: ${checks.pass} passed, ${checks.fail} failed, ${checks.pending} running`,
      }),
    );
  sub.append(`${stateOf(r as PrRow)} · @${r.author} · ${ago(r.updated)}`);
  if ('review' in r && REVIEW[r.review]) sub.append(` · ${REVIEW[r.review]}`);
  for (const l of r.labels.slice(0, 4)) sub.append(make('span', 'ghlabel', l));
  b.append(top, sub);
  b.onclick = () => goTo({ n: r.number, sub: 'conv' });
  return b;
}

/** Is this an https URL? */
// URLs in GitHub's data open only if they're https: (a commit status's targetUrl is whatever its sender set)
export const isHttps = (u: string) => /^https:\/\//i.test(u ?? '');

/* ---------- shared by the pull request and issue views ---------- */
/** The top of a pull request or issue: a back link (and `extra`, such as a menu button, across from it), the title
 *  and number, and one muted line of facts led by the state. */
export function header(title: string, n: number, back: string, state: string, facts: string[], extra?: HTMLElement) {
  const top = make('div', 'ghhead'),
    nav = make('div', 'ghnav'),
    h = make('h3');
  nav.append(
    button(`← ${back}`, 'ghback', () => goTo({ n: undefined })),
    make('span', 'spacer'),
  );
  if (extra) nav.append(extra);
  h.append(title, ' ', make('span', 'ghn', `#${n}`));
  const meta = make('p', 'ghfacts'),
    badge = make('span', 'ghstate', state);
  badge.dataset.state = state;
  meta.append(badge, ...facts.map(f => ` · ${f}`));
  top.append(nav, h, meta);
  return top;
}

/** A conversation: the description first, then the comments and reviews, oldest first. */
export function conversation(body: string, notes: Note[]) {
  const first = make('div', 'ghc md');
  first.innerHTML = md(body.trim() || '*No description.*');
  enhance(first);
  return [first, ...notes.sort((a, b) => a.when.localeCompare(b.when)).map(commentBox)];
}

/** One comment or review: who, when, what they decided, and the Markdown body. */
export function commentBox(c: Note) {
  const box = make('div', 'ghc'),
    who = make('p', 'ghwho'),
    text = make('div', 'md');
  who.append(make('b', '', `@${c.author}`), ` ${c.state ? `${reviewWord(c.state)} · ` : ''}${ago(c.when)}`);
  if (c.state) box.dataset.state = c.state.toLowerCase();
  text.innerHTML = md(c.body || '');
  enhance(text);
  box.append(who, ...(c.body ? [text] : []));
  return box;
}

/** A text box and its buttons ([label, cls, what it does with the text]), for comments and reviews. An action that
 *  resolves true went through: the box empties. */
export function writeBox(placeholder: string, buttons: [string, string, (text: string) => Promise<boolean>][]) {
  const box = make('form', 'ghreply'),
    ta = make('textarea'),
    row = make('div', 'row');
  ta.rows = 3;
  ta.placeholder = placeholder;
  ta.setAttribute('aria-label', placeholder);
  ta.addEventListener('keydown', e => e.stopPropagation());
  box.onsubmit = e => e.preventDefault();
  for (const [label, cls, act] of buttons) {
    const b = button(label, cls, async () => {
      if (await act(ta.value.trim())) ta.value = '';
    });
    b.type = 'button';
    row.append(b);
  }
  box.append(ta, row);
  return box;
}

/** Comment on a pull request or issue: asks first, then reloads the view to show it. */
export const commentOn = (kind: 'pr' | 'issue', n: number) => async (text: string) => {
  if (!text) return false;
  const r = await publish(
    'Post this comment?',
    `On ${kind === 'pr' ? 'pull request' : 'issue'} #${n}:\n\n${text}`,
    'Comment',
    { op: 'comment', kind, n, body: text },
    'Comment posted.',
  );
  if (r) showView();
  return !!r;
};

/* ---------- saved, and readable by Claude ---------- */
persist(
  'github',
  () => (win ? { rect: savedRect(win.el), view: win.failed ? { ...win.view, n: undefined } : win.view } : null),
  (s: { rect: Rect; view: View } | null) => {
    if (s) openGitHub(undefined, s.rect, s.view);
  },
);
referable('github', {
  icon: '⇄',
  label: () => 'GitHub',
  content: () => {
    const s = win?.seen,
      v = win?.view;
    if (!s || !v) return { text: 'The GitHub window (nothing loaded yet).' };
    const where = v.repo ? ` (the repository in ${v.repo}/)` : '';
    if (Array.isArray(s)) {
      if (v.tab === 'runs')
        return {
          text:
            `GitHub Actions workflow runs${where}:\n` +
            (s as Run[])
              .map(
                r =>
                  `${r.workflow}: ${r.title} (${r.branch}, ${r.state}${r.conclusion ? ` ${r.conclusion}` : ''}, ${r.url})`,
              )
              .join('\n'),
        };
      return {
        text:
          `GitHub ${v.tab === 'pr' ? 'pull requests' : 'issues'}${where} (${v.state}${v.q ? `, search: ${v.q}` : ''}${v.filter ? `, filter: ${v.filter}` : ''}):\n` +
          (s as (PrRow | IssueRow)[])
            .map(r => `#${r.number} ${r.title} (@${r.author}, ${stateOf(r as PrRow)})`)
            .join('\n'),
      };
    }
    return {
      text: `GitHub ${'diff' in s ? 'pull request' : 'issue'}${where} #${s.number}: ${s.title}\n${s.url}\n\n${s.body}`,
    };
  },
});
