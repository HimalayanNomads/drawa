// One repository in the Git window: its staged / changed / untracked files (click one for its diff), stage and unstage,
// recent commits, and its commit box (Claude can write the message), push and pull. With repos in subfolders the
// window shows one of these per repo, each a group you can fold; with only the project's own, just its lists.

import { changed } from '../../canvas/core/view';
import { blurb, chooser, installed, setWriter, who, writer } from '../../lib/agents';
import { api, post, q } from '../../lib/api';
import { button, confirmBox, ICON, iconButton, make, project } from '../../lib/dom';
import { isAbs } from '../../lib/paths';
import { diffPath, openable, openFileButton, unified } from '../../panels/diff';
import { expandable, textOf } from '../../panels/expand';
import { ghStrip, type Strip } from './gitgh';
import { picker } from './gitwt';

export interface GitFile {
  path: string;
  x: string;
  y: string;
  staged: [number, number];
  unstaged: [number, number];
}
export interface GitState {
  repo: boolean;
  missing?: boolean;
  error?: string;
  branch?: string;
  upstream?: boolean;
  ahead?: number;
  behind?: number;
  files?: GitFile[];
  total?: number;
  log?: { hash: string; subject: string; when: string; author: string }[];
  dir?: string; // a nested repo's folder, relative to the project
  nested?: GitState[]; // the project's own state only: the repos in its subfolders
  worktreesFailed?: boolean; // its worktree list couldn't be read this time: unknown, not empty
  worktrees?: GitState[]; // its linked worktrees: dir is their id (relative, or absolute when outside the project)
  main?: string; // a worktree's: the repo it belongs to ('' the project's own)
  locked?: boolean;
  head?: string; // a worktree's: git won't remove it; its commit, when detached
}

/** What a repo's view needs from the window around it. */
export interface Host {
  refresh(): Promise<void> | void;
  current(): Promise<boolean>; // the lists shown are git's now; when not, they're drawn again and the answer is false
  redraw(): void; // draw the last status again (a different checkout picked)
  open: Set<string>; // the diffs you opened, kept open across refreshes
}

export interface RepoView {
  dir: string; // '' for the project's own repo
  el: HTMLElement;
  head: HTMLButtonElement;
  files: HTMLElement;
  foot: HTMLElement;
  msg: HTMLTextAreaElement;
  out: HTMLElement;
  gh: Strip; // its pull request
  sig: string; // the state last drawn: a refresh that changes nothing leaves the DOM (and open diffs) alone
  st?: GitState;
  repo: string; // the repo it's a checkout of: dir, or a worktree's main repo
  wt: boolean; // a linked worktree of that repo
  line: HTMLElement; // the group's head line: its head, the checkout picker, sync and count
  pick?: HTMLSelectElement;
  checkouts: GitState[]; // the repo's checkouts, when it has worktrees: its own first
  busy?: boolean; // an op is running: a second click waits for it, not runs it again
}

/** Commit messages being written, by repo ('' the project's own): kept when the window closes, saved with the layout. */
export const drafts: Record<string, string> = {};
/** Groups you opened (true) or closed; the others are open while they have something to commit, push or pull. */
export const folds: Record<string, boolean> = {};
/** The worktree each repo shows, by repo (none: its own checkout). */
export const picks: Record<string, string> = {};

type GitReply = { ok?: boolean; out?: string; message?: string; error?: string; dirty?: boolean };
/** A git action. Never throws: a dead server comes back as a failed reply. */
export const gitPost = (body: object): Promise<GitReply> =>
  post('git', body).catch(e => ({ ok: false, out: (e as Error).message, error: (e as Error).message }));

/** A repo's name: its folder's, or the project's for the project's own. */
export const repoName = (dir: string) => dir.split('/').pop() || project.name;

/** One repository's group in the Git window: its head line, file lists, commit box and buttons. */
export function repoView(dir: string, repo: string, host: Host): RepoView {
  const el = make('section', 'ggroup'),
    line = make('div', 'ghl'),
    head = make('button', 'ghead'),
    files = make('div', 'gfiles');
  const foot = make('div', 'gfoot'),
    msg = make('textarea'),
    out = make('p', 'gout');
  const wt = dir !== repo;
  const v: RepoView = {
    dir,
    repo,
    wt,
    el,
    line,
    head,
    files,
    foot,
    msg,
    out,
    gh: ghStrip(dir, host.refresh),
    sig: '',
    checkouts: [],
  };
  head.onclick = () => {
    folds[dir] = !isOpen(v);
    changed();
    syncFold(v);
    if (isOpen(v)) v.gh.wake();
  };
  line.onclick = e => {
    if (e.target === line || (e.target as Element).matches('.gb,.n')) head.click();
  }; // the whole line folds, but the picker
  msg.rows = 2;
  msg.placeholder = dir
    ? `Commit message for ${wt ? dir.slice(dir.lastIndexOf('/') + 1) : repoName(dir)}`
    : 'Commit message'; // a worktree by its folder's name, not its whole path
  msg.setAttribute('aria-label', msg.placeholder);
  msg.value = drafts[dir] ?? '';
  msg.addEventListener('keydown', e => {
    e.stopPropagation();
    if (e.key === 'Enter' && (e.ctrlKey || e.metaKey)) commit(v, host);
  });
  msg.addEventListener('input', () => setDraft(dir, msg.value));
  foot.append(msg, out);
  line.append(head);
  el.append(line, v.gh.el, files, foot);
  return v;
}

/** Keep a repo's unsent commit message (saved with the layout); empty drops it. */
function setDraft(dir: string, text: string) {
  if (text) drafts[dir] = text;
  else delete drafts[dir];
  changed();
}

/** Show a git command's output (or error) under the repo's buttons. */
export function showOutput(v: RepoView, text: string, bad = false) {
  v.out.textContent = text;
  v.out.classList.toggle('bad', bad);
}

/** Is there anything to do in the repo (changes, commits to push or pull)? Such a repo's group starts open. */
const hasWork = (st?: GitState) => !!(st?.total || st?.ahead || st?.behind);
/** Is the repo's group open? (Its lists and pull request are in view, when the window is.) */
export const isOpen = (v: RepoView) => folds[v.dir] ?? hasWork(v.st);
/** Make the group's head say whether it's open. */
function syncFold(v: RepoView) {
  v.head.setAttribute('aria-expanded', String(isOpen(v)));
}

/** Draw the repo's state into its view: the group's head line, its lists, and its commit / push / pull buttons. */
export function fillRepo(v: RepoView, st: GitState, host: Host) {
  v.st = st;
  const chev = make('span', 'gchev');
  chev.innerHTML = ICON.open;
  const slash = v.repo.lastIndexOf('/'),
    sync = syncText(st),
    many = v.checkouts.length > 1;
  v.head.replaceChildren(
    chev,
    make('span', 'gp', repoName(v.repo)),
    make('span', 'gd', slash > 0 ? v.repo.slice(0, slash + 1) : ''),
  );
  const had = v.line.contains(document.activeElement) ? (document.activeElement as HTMLElement) : null;
  const gb = make('span', 'gb', st.repo ? (many ? sync : `${st.branch}${sync ? ` ${sync}` : ''}`) : 'unreadable');
  // the whole branch when the line is too narrow for it, and what the arrows mean
  gb.title = [
    many ? '' : (st.branch ?? ''),
    st.ahead ? `${st.ahead} to push` : '',
    st.behind ? `${st.behind} to pull` : '',
  ]
    .filter(Boolean)
    .join(' · ');
  const tail = make('span', 'gtail'); // the second line, under the name: the branch, or the picker standing in for it
  if (v.wt) tail.dataset.wt = ''; // showing a worktree, not the repo's own checkout: commits land there, so it stands out
  tail.append(...(many ? [picker(v, host)] : []), gb);
  v.line.replaceChildren(v.head, ...(st.total ? [make('span', 'n', `${st.total} changed`)] : []), tail);
  if (had?.isConnected && had !== document.activeElement) had.focus(); // moving the fold button or picker drops its focus
  v.head.title = st.repo
    ? `${v.dir || project.name}: ${st.total ? `${st.total} changed file${st.total === 1 ? '' : 's'}` : 'clean'}`
    : (st.error ?? '');
  syncFold(v);
  v.gh.el.hidden = !st.repo; // pull request status means nothing without a repository
  if (!st.repo) {
    v.files.replaceChildren(make('p', 'none', st.error ?? 'Could not read this repository.'));
    v.foot.hidden = true;
    return;
  }
  v.foot.hidden = false;
  const files = st.files ?? [];
  const staged = files.filter(f => f.x !== ' ' && f.x !== '?');
  const changedFiles = files.filter(f => f.y !== ' ' && f.x !== '?');
  const untracked = files.filter(f => f.x === '?');
  /** One list of files (staged, changes, untracked) with its count and its all-at-once button. */
  const section = (title: string, list: GitFile[], isStaged: boolean, action: [string, () => void]) => {
    if (!list.length) return [];
    const h = make('div', 'gsec');
    h.append(make('b', '', title), make('span', 'n', String(list.length)), button(action[0], '', action[1]));
    return [h, ...list.map(f => fileRow(v, f, isStaged, host))];
  };
  /** The files' paths. */
  const paths = (l: GitFile[]) => l.map(f => f.path);
  v.files.replaceChildren(
    ...section('Staged', staged, true, ['Unstage all', () => runOp(v, host, 'unstage', paths(staged))]),
    ...section('Changes', changedFiles, false, ['Stage all', () => runOp(v, host, 'stage', paths(changedFiles))]),
    ...section('Untracked', untracked, false, ['Stage all', () => runOp(v, host, 'stage', paths(untracked))]),
    ...(files.length ? [] : [make('p', 'none', 'Working tree clean.')]),
    ...((st.total ?? 0) > files.length
      ? [make('p', 'none', `…and ${st.total! - files.length} more changed files (the list stops at ${files.length}).`)]
      : []),
    ...(st.log?.length ? [commitsList(v, st.log, host)] : []),
  );
  // commit / push buttons reflect what's possible now
  const row2 = make('div', 'row');
  const { box: writeBox, b: write } = writeWith(
    (b, agent) => writeMessage(v, b, agent),
    n => `${n} reads the staged diff and drafts a message (you can edit it)`,
  );
  write.disabled = !staged.length;
  const commitBtn = button(
    staged.length ? `Commit ${staged.length} file${staged.length === 1 ? '' : 's'}` : 'Commit',
    'primary',
    () => commit(v, host),
  );
  commitBtn.disabled = !staged.length;
  row2.append(writeBox);
  if (st.behind) row2.append(button(`Pull ↓${st.behind}`, '', () => runOp(v, host, 'pull')));
  if (st.ahead || (!st.upstream && st.log?.length))
    row2.append(button(st.ahead ? `Push ↑${st.ahead}` : 'Push', '', () => pushRepo(v, host)));
  row2.append(commitBtn);
  v.foot.querySelector('.row')?.remove();
  v.msg.after(row2);
}

/** "↑2 ↓1": commits to push and to pull. */
export const syncText = (st: GitState) =>
  [st.ahead ? `↑${st.ahead}` : '', st.behind ? `↓${st.behind}` : ''].filter(Boolean).join(' ');

const STATUS: Record<string, [string, string]> = {
  M: ['M', 'modified'],
  A: ['A', 'added'],
  D: ['D', 'deleted'],
  R: ['R', 'renamed'],
  C: ['C', 'copied'],
  U: ['U', 'conflict'],
  '?': ['U', 'untracked'],
};

/** A changed file's row: its status, line counts and stage / unstage button; click it for its diff. */
function fileRow(v: RepoView, f: GitFile, isStaged: boolean, host: Host) {
  const code = isStaged ? f.x : f.y === ' ' ? f.x : f.y;
  const [letter, word] = STATUS[code] ?? [code, 'changed'];
  const [a, d] = isStaged ? f.staged : f.unstaged;
  const key = `${isStaged ? 's' : 'w'}:${f.path}`;
  const wrap = make('div', 'gfile'),
    r = make('div', 'grow');
  wrap.dataset.state = word;
  const folder = f.path.endsWith('/'); // an untracked folder is one row (git status --untracked-files=normal)
  // paths are the project's; a nested repo's rows show them from its own folder, which its group names
  const shown = !v.wt && v.dir && f.path.startsWith(`${v.dir}/`) ? f.path.slice(v.dir.length + 1) : f.path;
  const p = folder ? shown.slice(0, -1) : shown,
    slash = p.lastIndexOf('/');
  const name = make('button', 'gname');
  name.title = folder
    ? `${f.path} (untracked folder). Stage it to see its files.`
    : `${f.path} (${word}). Click for the diff.`;
  name.append(
    make('span', 'gs', letter),
    make('span', 'gp', p.slice(slash + 1) + (folder ? '/' : '')),
    make('span', 'gd', slash > 0 ? p.slice(0, slash + 1) : ''),
  );
  const stat = make('span', 's');
  if (a || d) stat.append(make('span', 'a', `+${a}`), ' ', make('span', 'r', `−${d}`));
  const act = iconButton(
    isStaged ? '<svg viewBox="0 0 16 16"><path d="M3.5 8h9"/></svg>' : ICON.plus,
    isStaged ? 'Unstage' : 'Stage',
    () => runOp(v, host, isStaged ? 'unstage' : 'stage', [f.path]),
  );
  // a deleted file has nothing on disk to open; an untracked folder isn't a file. Paths are the project's: a nested
  // repo's open as they are
  // a worktree's paths are its own folder's: opened through the project's path, none when it lies outside the project
  const proj = !v.wt ? f.path : isAbs(v.dir) ? '' : `${v.dir}/${f.path}`;
  const opens = !folder && word !== 'deleted' && !!proj;
  // back to HEAD (or, for a Changes row, to what's staged): only a file HEAD has, so nothing new is deleted
  const discard = 'MD'.includes(code)
    ? [iconButton(UNDO, 'Discard changes (git restore)', () => discardFile(v, host, f, isStaged))]
    : [];
  r.append(name, stat, ...(opens ? [openFileButton(proj, () => wrap.querySelector('.diff'))] : []), ...discard, act);
  wrap.append(r);
  /** Show or hide the file's diff under its row. */
  const toggle = async () => {
    const open = wrap.querySelector('.diff');
    wrap.classList.toggle('open', !open);
    name.setAttribute('aria-expanded', String(!open));
    if (open) {
      open.remove();
      host.open.delete(key);
      return;
    }
    host.open.add(key);
    try {
      const { diff } = await api<{ diff: string }>(
        `git/diff?repo=${q(v.dir)}&path=${q(f.path)}&staged=${isStaged ? 1 : 0}`,
      );
      const d = wrap.appendChild(unified(diff));
      d.dataset.repo = v.dir; // find references searches the repo the diff is from
      if (opens) openable(d, proj); // its new side is the file as staged or as it is: line numbers that match it
      if (opens)
        expandable(d, textOf(isStaged ? `git/blob?repo=${q(v.dir)}&rev=&path=${q(f.path)}` : `file?path=${q(proj)}`));
    } catch (e) {
      // not an empty open row: closed again, and why
      wrap.classList.remove('open');
      name.setAttribute('aria-expanded', 'false');
      host.open.delete(key);
      showOutput(v, `Couldn't load the diff of ${f.path}: ${(e as Error).message}`, true);
    }
  };
  if (folder) return wrap;
  name.onclick = toggle;
  if (host.open.has(key)) toggle(); // keep a diff you opened open across refreshes
  return wrap;
}

/** The repo's recent commits; click one to see what it changed. */
function commitsList(v: RepoView, log: NonNullable<GitState['log']>, host: Host) {
  const d = make('details', 'glog'),
    s = make('summary');
  s.append(make('b', '', 'Recent commits'));
  d.append(
    s,
    ...log.map(c => {
      const wrap = make('div'),
        r = make('button', 'gc'),
        key = `c:${c.hash}`;
      r.append(make('code', '', c.hash), make('span', 'gm', c.subject), make('span', 'gw', c.when));
      r.title = `${c.hash} · ${c.author} · ${c.when}. Click for what it changed.`;
      r.setAttribute('aria-expanded', 'false');
      wrap.append(r);
      /** Show or hide a commit's changes under its row. */
      const toggle = async () => {
        const open = wrap.querySelector('.gshow');
        r.setAttribute('aria-expanded', String(!open));
        if (open) {
          open.remove();
          host.open.delete(key);
          return;
        }
        host.open.add(key);
        const box = wrap.appendChild(make('div', 'gshow')); // placed before the fetch so a second click closes it
        try {
          const { diff } = await api<{ diff: string }>(`git/show?repo=${q(v.dir)}&hash=${q(c.hash)}`);
          if (box.isConnected) box.replaceWith(commitDiff(v, c.hash, diff));
        } catch (e) {
          box.remove();
          r.setAttribute('aria-expanded', 'false');
          host.open.delete(key);
          showOutput(v, `Couldn't load commit ${c.hash}: ${(e as Error).message}`, true);
        }
      };
      r.onclick = toggle;
      if (host.open.has(key)) {
        d.open = true;
        toggle();
      } // kept open across refreshes, as files' diffs are
      return wrap;
    }),
  );
  return d;
}

/** A commit's patch, one unified() diff per file under its path, each showing more of the file at that commit. */
function commitDiff(v: RepoView, hash: string, patch: string) {
  const box = make('div', 'gshow');
  const files = patch.split(/^(?=diff --git )/m).filter(f => f.startsWith('diff --git '));
  if (!files.length) box.append(make('p', 'none', 'No changes in this project folder.'));
  for (const f of files) {
    const path = diffPath(f);
    const d = unified(f);
    d.dataset.repo = v.dir; // find references searches the repo the diff is from
    expandable(d, textOf(`git/blob?repo=${q(v.dir)}&rev=${hash}&top=1&path=${q(path)}`)); // a patch's paths are from the repo's top
    box.append(make('div', 'gcf', path), d);
  }
  return box;
}

/** Run `fn` unless another op of the repo's is running; its buttons look busy meanwhile. */
async function busy(v: RepoView, fn: () => Promise<void>) {
  if (v.busy) return;
  v.busy = true;
  v.foot.ariaBusy = v.files.ariaBusy = 'true';
  try {
    await fn();
  } finally {
    v.busy = false;
    v.foot.ariaBusy = v.files.ariaBusy = null;
  }
}

/** Run a git operation (stage, unstage, pull…) on the repo, show its output, and redraw. */
const runOp = (v: RepoView, host: Host, o: string, paths?: string[], more?: object) =>
  busy(v, async () => {
    if (o === 'pull') showOutput(v, 'Pulling…');
    const r = await gitPost({ op: o, repo: v.dir, paths, ...more });
    showOutput(v, r.ok ? (o === 'pull' ? r.out || 'Up to date.' : '') : (r.out ?? 'Failed'), !r.ok);
    await host.refresh(); // the new buttons are drawn before another click counts
  });

/** The discard button's icon: an arrow turning back. */
const UNDO = '<svg viewBox="0 0 16 16"><path d="M5.5 3 2.5 6l3 3M2.5 6h7a4 4 0 0 1 0 8H7"/></svg>';

/** git restore one file, once you've said so: the edits are gone for good (git keeps no copy of unstaged work). */
async function discardFile(v: RepoView, host: Host, f: GitFile, isStaged: boolean) {
  const both = isStaged && f.y !== ' ';
  const what = isStaged
    ? `its staged changes${both ? ' and the edits not staged yet' : ''} are`
    : 'the changes not staged yet are';
  if (
    !(await confirmBox(
      `Discard changes to ${f.path.split('/').pop()}?`,
      `${f.path} goes back to ${isStaged ? 'the last commit' : f.x === ' ' ? 'the last commit' : 'what is staged'}: ${what} lost, and can't be brought back.`,
      'Discard',
    ))
  )
    return;
  if (!(await host.current()))
    return showOutput(v, `The lists changed since you looked: check ${f.path} again, then discard.`, true);
  runOp(v, host, 'discard', [f.path], { staged: isStaged });
}

/** Commit what's staged with the typed message. */
const commit = (v: RepoView, host: Host) =>
  busy(v, async () => {
    // first: the staged list shown may be old (a poll holds changes while you read a diff), and git commits what it has
    if (!(await host.current()))
      return showOutput(v, 'The lists changed since you looked: check what is staged, then commit again.', true);
    const message = v.msg.value.trim();
    const st = v.st,
      files = st?.files ?? [];
    // a capped list can hide staged files; then the server's commit op says if there's nothing to commit
    if ((st?.total ?? 0) <= files.length && !files.some(f => f.x !== ' ' && f.x !== '?'))
      return showOutput(v, 'Nothing staged to commit: stage the files to include first.', true);
    if (!message) {
      v.msg.focus();
      return showOutput(v, `Write a commit message first (or let ${who(writer())} write one).`, true);
    }
    const r = await gitPost({ op: 'commit', repo: v.dir, message });
    if (r.ok) {
      v.msg.value = '';
      setDraft(v.dir, '');
      showOutput(v, r.out?.split('\n')[0] ?? 'Committed.');
      v.gh.refresh();
    } else showOutput(v, r.out ?? 'Commit failed', true);
    await host.refresh();
  });

/** Push the branch, after asking: it publishes your commits. */
const pushRepo = (v: RepoView, host: Host) =>
  busy(v, async () => {
    const where = v.dir ? ` of ${v.dir}` : '';
    if (
      !(await confirmBox(
        'Push to the remote?',
        `Your commits on this branch${where} are uploaded to the remote repository, where others can see them.`,
        'Push',
      ))
    )
      return;
    if (!(await host.current()))
      return showOutput(v, 'The commits changed since you looked: check them, then push again.', true);
    showOutput(v, 'Pushing…');
    const r = await gitPost({ op: 'push', repo: v.dir });
    if (r.ok) v.gh.refresh();
    showOutput(v, r.ok ? r.out?.split('\n').pop() || 'Pushed.' : (r.out ?? 'Push failed'), !r.ok);
    await host.refresh();
  });

/** "Write with <agent>", and a ▾ to pick which agent writes when more than one installed can (remembered, this
 *  browser). `tip` says what it reads, given the agent's name. */
export function writeWith(run: (b: HTMLButtonElement, agent: string) => void, tip: (name: string) => string) {
  const box = make('span', 'writewith'),
    b = button('', 'ai', () => run(b, writer()));
  /** Name the agent that writes commit messages on the Write button. */
  const label = () => {
    b.textContent = `Write with ${who(writer())}`;
    b.title = tip(who(writer()));
  };
  label();
  box.append(b);
  const can = installed().filter(a => a.canWrite);
  if (can.length > 1)
    box.append(
      chooser(
        'Who writes it',
        can.map(a => ({ value: a.name, text: a.title, desc: blurb(a.name) })),
        writer(),
        v => {
          setWriter(v);
          label();
        },
      ),
    );
  return { box, b };
}

/** Have an agent write a commit message from the staged changes, into the message box. */
async function writeMessage(v: RepoView, b: HTMLButtonElement, agent: string) {
  b.disabled = true;
  const label = b.textContent;
  b.textContent = 'Writing…';
  const r = await gitPost({ op: 'message', repo: v.dir, backend: agent });
  b.textContent = label;
  b.disabled = false;
  if (r.message) {
    v.msg.value = r.message;
    setDraft(v.dir, r.message);
    v.msg.style.height = 'auto';
    v.msg.style.height = `${Math.min(160, v.msg.scrollHeight)}px`;
    showOutput(v, '');
  } else showOutput(v, r.error ?? `${who(agent)} could not write a message.`, true);
}

/** A worktree's folder for messages: its path in the project, or the last two parts of one outside it. */
export const wtFolder = (dir: string) => (isAbs(dir) ? `…/${dir.split('/').slice(-2).join('/')}` : dir);
