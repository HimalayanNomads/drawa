import { onCanvas } from '../../canvas/core/items';
import { menuSection } from '../../canvas/core/menu';
import { centerOn } from '../../canvas/core/placement';
import { expand } from '../../canvas/core/window';
import { getPref, setPref, who } from '../../lib/agents';
import { api, post, q } from '../../lib/api';
import { ago, button, make, notice, project, toast, truncate, uuid } from '../../lib/dom';
import { command } from '../../lib/keys';
import { onOwner, ownsServer } from '../../lib/tabs';
import type { Session } from '../../types/session';
import { worksElsewhere } from './history';
import { askPermission, browserNotify } from './notify';
import { cards, cur, focus } from './session';

interface HostRun {
  id: string;
  cardId: string;
  title: string;
  state: 'queued' | 'running' | 'done' | 'failed' | 'attention';
  message?: string;
  output?: string;
  screenshot?: string;
  createdAt: number;
  finishedAt?: number;
  runAt?: number;
}

interface HostRuns {
  enabled: boolean;
  desktop?: boolean;
  runs: HostRun[];
}

const CONTEXT_CHARS = 12_000;
const PROMPT_CHARS = 8_000;
const POLL_ACTIVE_MS = 2_500;
const POLL_IDLE_MS = 15_000;
const stateLabels: Record<HostRun['state'], string> = {
  queued: 'Host run queued',
  running: 'Host run running',
  done: 'Host run finished',
  failed: 'Host run failed',
  attention: 'Host run needs attention',
};

const isActive = (run: HostRun) => run.state === 'queued' || run.state === 'running';
const isScheduled = (run: HostRun) => run.state === 'queued' && !!run.runAt && run.runAt * 1000 > Date.now();
const runDate = (timestamp: number) =>
  new Date(timestamp * 1000).toLocaleString(undefined, { dateStyle: 'medium', timeStyle: 'short' });
const runLabel = (run: HostRun) =>
  isScheduled(run) ? `Host run scheduled · ${runDate(run.runAt!)}` : stateLabels[run.state];

let enabled = false;
let nativeAlerts = false;
let runs: HostRun[] = [];
let poll = 0;
let revision = 0;
let inFlight = false;
let toolbar: HTMLButtonElement | undefined;
let history: { dialog: HTMLDialogElement; list: HTMLElement } | undefined;
let result: HTMLDialogElement | undefined;
const sending = new Set<string>();
let activeCards = new Set<string>();
const key = (kind: string) => `drawa:host-runs:${kind}:${project.root}`;

function storedIds(kind: string) {
  try {
    const ids: unknown = JSON.parse(getPref(key(kind)) || '[]');
    return new Set(Array.isArray(ids) ? ids.filter((id): id is string => typeof id === 'string') : []);
  } catch {
    return new Set<string>();
  }
}

function updateActive() {
  activeCards = new Set(runs.filter(isActive).map(run => run.cardId));
  setPref(key('active'), JSON.stringify([...activeCards, ...sending]));
}

const locked = (session: Session) => sending.has(session.cid) || activeCards.has(session.cid);

/** Keep the draft editable while host work owns the card. */
export function canSendLocally(session: Session) {
  if (!locked(session)) return true;
  toast('This card has a host run in progress. You can prepare your next message.');
  return false;
}

function canHandOff(session: Session) {
  return (
    enabled &&
    !worksElsewhere(session) && // the host would run it in this project
    session.card.isConnected &&
    !session.pending &&
    !session.bg &&
    !session.asks.size &&
    !session.replaying &&
    !session.transferring &&
    !locked(session)
  );
}

function updateCard(session: Session) {
  const controls = session.card.querySelector<HTMLElement>('.host-run-actions');
  if (!controls) return;
  const latest = runs.find(run => run.cardId === session.cid);
  const current = runs.find(run => run.cardId === session.cid && isActive(run));
  const run = current ?? latest;
  const running = locked(session);
  controls.hidden = (!enabled || worksElsewhere(session)) && !running && !run;
  const start = controls.querySelector<HTMLButtonElement>('.host-run-start')!;
  start.hidden = !enabled || running || worksElsewhere(session);
  const view = controls.querySelector<HTMLButtonElement>('.host-run-view')!;
  view.hidden = !running && !run;
  view.textContent = current ? runLabel(current) : running ? 'Host run pending' : run ? runLabel(run) : '';
  view.onclick = () => (run ? openRun(run) : showHostRuns());
}

/** A card can be restored before the host list arrives. Populate the same controls when it does. */
export function addHostControls(session: Session) {
  const controls = make('div', 'host-run-actions');
  controls.append(
    button('Continue on host', 'host-run-start', () => continueOnHost(session)),
    button('', 'host-run-view', showHostRuns),
  );
  session.card.querySelector('.dock')?.prepend(controls);
  updateCard(session);
}

/** Take the latest visible text directly from the main conversation, where it can span more than one backend. */
function getTranscript(session: Session) {
  let remaining = CONTEXT_CHARS;
  const entries: string[] = [];
  for (let row = session.log.lastElementChild; row && remaining > 0; row = row.previousElementSibling) {
    if (!(row instanceof HTMLElement) || row.matches('.failed,.queued')) continue;
    const user = row.matches('.me');
    if (!user && !row.matches('.md')) continue;
    const text = (user ? row.firstChild?.textContent : row.textContent)?.trim();
    if (!text) continue;
    const speaker = user ? 'User' : who(row.dataset.backend ?? session.backend);
    const entry = truncate(`${speaker}: ${text}`, remaining, '…');
    entries.push(entry);
    remaining -= entry.length + 2;
  }
  return entries.reverse().join('\n\n');
}

function prefillPrompt(session: Session) {
  if (session.ta.value.trim()) return session.ta.value.trim();
  const selection = getSelection();
  if (selection && session.card.contains(selection.anchorNode) && session.card.contains(selection.focusNode)) {
    const text = selection.toString().trim();
    if (text) return text;
  }
  return session.card.querySelector('.tasks li.in_progress')?.textContent?.trim() ?? '';
}

function makeDialog(title: string, classes: string) {
  const dialog = make('dialog', `prompt host-run-dialog ${classes}`);
  const heading = make('h2', '', title);
  heading.id = `host-run-${uuid()}`;
  dialog.setAttribute('aria-labelledby', heading.id);
  dialog.append(heading);
  dialog.addEventListener('close', () => dialog.remove(), { once: true });
  return document.body.appendChild(dialog);
}

function field(label: string, input: HTMLInputElement | HTMLTextAreaElement) {
  const wrapper = make('label', 'host-run-field');
  wrapper.append(label, input);
  return wrapper;
}

function toPreviewURL(value: string) {
  const parsed = new URL(value);
  if (
    !['http:', 'https:'].includes(parsed.protocol) ||
    !['localhost', '127.0.0.1', '[::1]'].includes(parsed.hostname) ||
    parsed.username ||
    parsed.password
  )
    throw new Error('Enter a preview URL on localhost, 127.0.0.1 or [::1].');
  return value;
}

function continueOnHost(session: Session) {
  if (!canHandOff(session)) {
    return toast(
      worksElsewhere(session)
        ? 'This card works on another person’s project, not this one.'
        : locked(session)
          ? 'This card already has a host run.'
          : 'Wait for this card to be idle.',
    );
  }
  const dialog = makeDialog('Continue on host', 'host-run-form');
  const form = make('form');
  const prompt = make('textarea');
  prompt.value = truncate(prefillPrompt(session), PROMPT_CHARS);
  prompt.rows = 4;
  prompt.maxLength = PROMPT_CHARS;
  prompt.required = true;
  prompt.autofocus = true;
  const preview = make('input');
  preview.type = 'text';
  preview.inputMode = 'url';
  preview.placeholder = 'http://localhost:3000';
  const schedule = make('input');
  schedule.type = 'datetime-local';
  const error = make('div', 'host-run-error');
  error.setAttribute('role', 'alert');
  const actions = make('div', 'row');
  const submit = make('button', 'btn primary', 'Start run');
  submit.type = 'submit';
  schedule.oninput = () => (submit.textContent = schedule.value ? 'Schedule run' : 'Start run');
  actions.append(
    button('Cancel', '', () => dialog.close()),
    submit,
  );
  form.append(
    make('p', '', `The configured host receives your task and recent conversation text from “${session.title}”.`),
    field('Task', prompt),
    field('Preview URL (optional)', preview),
    field('Run at (optional, local time)', schedule),
    error,
    actions,
  );
  dialog.append(form);

  const id = uuid();
  form.onsubmit = async event => {
    event.preventDefault();
    const task = prompt.value.trim();
    const runAt = schedule.value ? Math.floor(new Date(schedule.value).getTime() / 1000) : undefined;
    let previewUrl: string | undefined;
    try {
      if (!canHandOff(session)) throw new Error('Wait for this card to be idle.');
      if (!task) throw new Error('Enter a task for the host.');
      if (runAt !== undefined && !(runAt * 1000 > Date.now())) throw new Error('Choose a time in the future.');
      if (preview.value.trim()) previewUrl = toPreviewURL(preview.value.trim());
    } catch (failure) {
      error.textContent =
        failure instanceof TypeError ? 'Enter a complete URL on localhost.' : (failure as Error).message;
      return;
    }
    error.textContent = '';
    submit.disabled = true;
    if (!nativeAlerts) askPermission();
    sending.add(session.cid);
    setPref(key('active'), JSON.stringify([...activeCards, ...sending]));
    updateCard(session);
    try {
      const { run }: { run: HostRun } = await post('remote', {
        id,
        cardId: session.cid,
        title: session.title,
        backend: session.backend,
        model: session.model,
        effort: session.effort,
        transcript: getTranscript(session),
        prompt: task,
        previewUrl,
        runAt,
      });
      runs = [run, ...runs.filter(existing => existing.id !== run.id)];
      if (dialog.open) dialog.close();
    } catch (failure) {
      const message = (failure as Error).message;
      if (dialog.open) error.textContent = message;
      else toast(message);
    } finally {
      revision++;
      sending.delete(session.cid);
      updateActive();
      updateCard(session);
      drawHistory();
      submit.disabled = false;
      void refreshRuns();
    }
  };
  dialog.showModal();
}

function showHostRuns() {
  if (!enabled && !runs.length && !activeCards.size) return toast('No host runs are available.');
  if (history?.dialog.open) return;
  const dialog = makeDialog('Host runs', 'host-run-history');
  const list = make('div', 'host-runs-list');
  const actions = make('div', 'row');
  actions.append(button('Close', '', () => dialog.close()));
  dialog.append(list, actions);
  history = { dialog, list };
  drawHistory();
  dialog.showModal();
  void refreshRuns();
}

function drawHistory() {
  if (!history?.dialog.open && !history?.dialog.isConnected) return;
  const { dialog, list } = history;
  const selected = (document.activeElement as HTMLElement | null)?.dataset.run;
  const rows = runs.map(run => {
    const pick = button(run.title, 'host-run-entry', () => {
      dialog.close();
      openRun(run);
    });
    pick.dataset.run = run.id;
    pick.append(make('span', '', `${runLabel(run)} · ${ago(run.finishedAt ?? run.createdAt)}`));
    return pick;
  });
  list.replaceChildren(...(rows.length ? rows : [make('p', '', 'No host runs yet.')]));
  if (selected) rows.find(row => row.dataset.run === selected)?.focus();
}

function openRun(summary: HostRun) {
  result?.close();
  const card = cards.find(session => session.cid === summary.cardId);
  if (card) {
    expand(card.card);
    focus(card);
    if (onCanvas(card.card)) centerOn(card.card);
    else card.card.scrollIntoView({ block: 'nearest' });
  }
  const dialog = (result = makeDialog(summary.title, 'host-run-result'));
  const content = make('div');
  const actions = make('div', 'row');
  actions.append(
    button('Host runs', '', () => {
      dialog.close();
      showHostRuns();
    }),
    button('Close', '', () => dialog.close()),
  );
  dialog.append(content, actions);
  const render = (run: HostRun) => {
    content.replaceChildren(make('p', 'host-run-summary', runLabel(run)));
    if (run.message) content.append(make('p', '', run.message));
    if (run.screenshot) {
      const image = make('img', 'host-run-screenshot');
      image.alt = 'Screenshot from the host preview';
      image.src = `data:image/png;base64,${run.screenshot}`;
      content.append(image);
    }
    if (run.output) content.append(make('pre', 'host-run-output', run.output));
  };
  render(summary);
  dialog.showModal();
  api<{ run: HostRun }>(`remote?id=${q(summary.id)}`).then(
    ({ run }) => {
      if (dialog.open) render(run);
    },
    failure => {
      if (dialog.open) content.append(make('p', 'host-run-error', (failure as Error).message));
    },
  );
}

function announceFinished(run: HostRun) {
  const show = button('Show', '', () => {
    alert.remove();
    openRun(run);
  });
  show.setAttribute('aria-label', `Show host result for ${run.title}`);
  const dismiss = button('Dismiss', '', () => alert.remove());
  const heading = stateLabels[run.state];
  const alert = notice(`${heading} · ${run.title}`, show, dismiss);
  if (nativeAlerts) return;
  browserNotify('finished', heading, run.title, run.id, {
    silent: false,
    whenAway: false,
    onClick: () => {
      alert.remove();
      openRun(run);
    },
  });
}

async function refreshRuns() {
  if (inFlight || !ownsServer()) return;
  inFlight = true;
  clearTimeout(poll);
  const requested = revision;
  try {
    const snapshot = await api<HostRuns>('remote');
    if (!Array.isArray(snapshot.runs) || requested !== revision) return;
    enabled = snapshot.enabled;
    nativeAlerts = !!snapshot.desktop;
    const changed = JSON.stringify(runs) !== JSON.stringify(snapshot.runs);
    runs = snapshot.runs;
    updateActive();
    if (toolbar) toolbar.hidden = !enabled && !runs.length && !activeCards.size;
    cards.forEach(updateCard);
    if (changed) drawHistory();
    if (!ownsServer()) return;
    const seen = storedIds('seen');
    for (const run of runs) {
      if (isActive(run) || seen.has(run.id)) continue;
      seen.add(run.id);
      announceFinished(run);
    }
    setPref(key('seen'), JSON.stringify([...seen].slice(-500)));
  } catch {
    // Keep last-known active cards locked while the server is unreachable.
  } finally {
    inFlight = false;
    const running = activeCards.size && (!runs.length || runs.some(run => isActive(run) && !isScheduled(run)));
    if (ownsServer()) poll = window.setTimeout(refreshRuns, running ? POLL_ACTIVE_MS : POLL_IDLE_MS);
  }
}

/** Start reading the server's run history after restoring the canvas, so alert clicks can find their card. */
export function startHostRuns(toolbarTail: HTMLElement) {
  toolbar = button('Host runs', '', showHostRuns);
  toolbar.hidden = true;
  toolbarTail.append(toolbar);
  activeCards = storedIds('active');
  cards.forEach(updateCard);
  onOwner(owner => {
    if (owner) void refreshRuns();
    else clearTimeout(poll);
  });
  window.addEventListener('online', refreshRuns);
  window.addEventListener('focus', refreshRuns);
  window.addEventListener('storage', event => {
    if (event.key !== key('active')) return;
    activeCards = storedIds('active');
    cards.forEach(updateCard);
  });
  void refreshRuns();
}

command({ label: 'Host runs', group: 'Windows', run: showHostRuns });
command({
  label: 'Continue on host',
  group: 'Windows',
  run: () => (cur ? continueOnHost(cur) : toast('Select a session card first.')),
});
menuSection('Host', elements => {
  const session = elements.length === 1 && cards.find(card => card.card === elements[0]);
  return session && canHandOff(session) ? [{ label: 'Continue on host', run: () => continueOnHost(session) }] : [];
});
