// Workspaces under the hub: their button beside the project's name, Ctrl+K entries and the manage dialog. Only here
// does the page talk to the hub itself (no /w/<id> prefix).
import { finderSource } from '../canvas/core/find';
import { type MenuItem, menuSection, openMenu } from '../canvas/core/menu';
import { base } from '../lib/base';
import { $, make, toast } from '../lib/dom';

interface Workspace {
  id: string;
  name: string;
  root: string;
  status: 'stopped' | 'starting' | 'running' | 'crashed';
  open: boolean;
  working: number; // cards mid-turn
  asks: number; // approvals waiting for you
}
interface Listing {
  path: string;
  parent: string;
  dirs: string[];
}

const here = base.slice('/w/'.length);
let list: Workspace[] = [];

/** The hub's answer, or an Error carrying its words. A `body` makes it a POST. */
async function hub<T>(path: string, body?: object): Promise<T> {
  const r = await fetch(
    `/api/hub/${path}`,
    body && { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify(body) },
  ).catch(() => null);
  const j = await r?.json().catch(() => null);
  if (!r?.ok) throw new Error(j?.error ?? 'Drawa’s server isn’t reachable');
  return j;
}

const waiting = new Set<string>(); // the other workspaces already announced as waiting

/** Fetch the list again (the menu and Ctrl+K show what the last fetch got), and say when another workspace starts
 *  waiting for you. */
async function loadWorkspaces() {
  list = await hub<Workspace[]>('workspaces').catch(() => list);
  for (const w of list) {
    if (w.id === here || !w.asks) waiting.delete(w.id);
    else if (!waiting.has(w.id)) {
      waiting.add(w.id);
      toast(`${w.name} needs your approval.`);
    }
  }
  const button = $('#btn-spaces');
  button.dataset.state = waiting.size ? 'asking' : '';
  button.title = waiting.size ? 'Workspaces: one needs you' : 'Workspaces';
}

/** A workspace's state in a word, for its row. */
function stateOf(w: Workspace) {
  if (w.id === here) return 'here';
  if (w.asks) return 'needs you';
  if (w.working) return 'working';
  if (w.status === 'stopped') return 'asleep';
  return w.status === 'crashed' ? 'crashed' : undefined;
}

/** Go to an open workspace, restarting one that crashed. */
async function switchTo(w: Workspace) {
  if (w.id === here) return;
  if (w.status !== 'crashed' || (await hubOp('restart', w))) go(w.id);
}

async function hubOp(op: 'close' | 'restart', w: Workspace) {
  try {
    await hub(op, { id: w.id });
  } catch (e) {
    toast((e as Error).message);
    return false;
  }
  await loadWorkspaces();
  return true;
}

// Switching is a page load: each workspace's canvas is restored from storage and its agents and terminals, which
// kept running in their own server, are picked up again.
// ponytail: a full reload per switch; swapping the canvas in place would need every module to reset its state.
const go = (id: string) => location.assign(`/w/${id}/`);

/** Open a folder as a workspace, here or in a new tab. The new tab is made before the request: after it, a browser
 *  may treat window.open as a pop-up and block it. */
async function openFolder(root: string, newTab: boolean) {
  const tab = newTab ? window.open('', '_blank') : null;
  try {
    const { id } = await hub<{ id: string }>('open', { root });
    (tab ?? window).location.assign(`${location.origin}/w/${id}/`);
    return true;
  } catch (e) {
    tab?.close();
    toast((e as Error).message);
    return false;
  }
}

/** Stop a workspace's server. Closing the one on screen moves to another, or asks for a folder. */
async function close(w: Workspace) {
  if (!(await hubOp('close', w))) return false;
  if (w.id !== here) return true;
  const other = list.find(o => o.open);
  if (other) go(other.id);
  else toast('Workspace closed. Open a folder to carry on.');
  return true;
}

const row = (label: string, note: string, run: () => void) => {
  const b = make('button', 'of-row');
  b.type = 'button';
  b.append(make('span', '', label), make('small', '', note));
  b.onclick = run;
  return b;
};

/** The Workspaces dialog: switch between or close the open ones, reopen a recent one, or open another folder by
 *  typing a path or walking the folders. */
export async function openFolderDialog() {
  const d = $<HTMLDialogElement>('#open-folder');
  if (d.open) return;
  const input = d.querySelector('input')!,
    error = d.querySelector('.of-error')!,
    dirs = d.querySelector<HTMLElement>('.of-list')!,
    known = d.querySelector<HTMLElement>('.of-recent')!;
  let shown = '';
  const pick = async (root: string, newTab = false) => {
    if (await openFolder(root, newTab)) d.close();
  };
  const browse = async (path: string) => {
    try {
      const at = await hub<Listing>(`dirs?path=${encodeURIComponent(path)}`);
      shown = input.value = at.path;
      error.textContent = '';
      dirs.replaceChildren(
        ...(at.parent ? [row('..', 'up', () => browse(at.parent))] : []),
        ...at.dirs.map(name => row(name, '', () => browse(`${at.path.replace(/\/$/, '')}/${name}`))),
      );
      dirs.scrollTop = 0;
    } catch (e) {
      error.textContent = (e as Error).message;
    }
  };
  const showKnown = () => {
    const entry = (w: Workspace) => {
      const line = make('div', 'of-ws');
      const note = w.open ? (stateOf(w) ?? w.root) : w.root;
      line.append(row(w.name, note, () => (w.open ? (w.id === here ? d.close() : go(w.id)) : void pick(w.root))));
      if (w.open) {
        const x = make('button', 'btn', 'Close');
        x.type = 'button';
        x.title = `Close ${w.name}: stops its agents and terminals`;
        x.onclick = async () => {
          if (await close(w)) showKnown();
        };
        line.append(x);
      }
      return line;
    };
    const open = list.filter(w => w.open),
      closed = list.filter(w => !w.open);
    known.replaceChildren(
      ...(open.length ? [make('h3', '', 'Open'), ...open.map(entry)] : []),
      ...(closed.length ? [make('h3', '', 'Recent'), ...closed.map(entry)] : []),
    );
  };
  d.querySelector('form')!.onsubmit = e => {
    e.preventDefault();
    browse(input.value.trim());
  };
  // a path typed but not yet listed is what's meant
  const typed = () => input.value.trim() || shown;
  d.querySelector<HTMLButtonElement>('.of-open')!.onclick = () => pick(typed());
  d.querySelector<HTMLButtonElement>('.of-newtab')!.onclick = () => pick(typed(), true);
  d.querySelector<HTMLButtonElement>('.of-cancel')!.onclick = () => d.close();
  await loadWorkspaces();
  showKnown();
  d.showModal();
  input.focus();
  await browse(shown || (list.find(w => w.id === here)?.root ?? ''));
}

const items = (): MenuItem[] => [
  ...list.filter(w => w.open).map(w => ({ label: w.name, note: stateOf(w), run: () => void switchTo(w) })),
  { label: 'Open or manage…', run: () => void openFolderDialog() },
];

/** Under a hub: show the button, keep the list fresh and register it with the menu and Ctrl+K. */
export function startWorkspaces() {
  menuSection('Workspaces', items, true);
  finderSource('Workspaces', () =>
    list.map(w => ({
      title: w.name,
      excerpt: w.root,
      run: () => {
        if (w.open) void switchTo(w);
        else void openFolder(w.root, false);
      },
    })),
  );
  const button = $<HTMLButtonElement>('#btn-spaces');
  button.hidden = false;
  button.onclick = async () => {
    await loadWorkspaces();
    const box = button.getBoundingClientRect();
    openMenu([], box.left, box.bottom + 6, ['Workspaces'], button);
  };
  // ponytail: polled, so news is up to 10s old; an event stream from the hub if that's too slow
  setInterval(() => {
    if (!document.hidden) void loadWorkspaces();
  }, 10_000);
  void loadWorkspaces();
}
