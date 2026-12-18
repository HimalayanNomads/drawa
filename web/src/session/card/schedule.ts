// Scheduled messages: a message for a session card, sent at a set time by the machine running Drawa (the server
// keeps and sends them, see internal/schedule), so it goes out with every tab closed and the phone locked. Each card
// lists its own above the message box, with Cancel. A job holds only the text: the card's send settings (session,
// mode, model, backend, handover context, usage limit) are kept current on the server whenever the page saves, so
// the message goes out with whatever the card has by then.
import { menuSection } from '../../canvas/core/menu';
import { api, post } from '../../lib/api';
import { button, make, toast, uuid } from '../../lib/dom';
import { command } from '../../lib/keys';
import { persist } from '../../lib/store';
import type { Session } from '../../types/session';
import { addHandoverContext } from './handover';
import { attach } from './live';
import { cards, cur } from './session';

interface Job {
  id: string;
  cid: string;
  title: string;
  text: string;
  at: number;
  error?: string;
}

const TEXT_CHARS = 32_000;
const POLL_MS = 30_000;
let jobs: Job[] = [];
const synced = new Map<string, string>(); // cid -> the settings last sent for its jobs

/** What the card's message box would send with now, minus the message: the server adds the text when it's due. */
function cardSettings(S: Session) {
  const context = addHandoverContext(S, '', '');
  return {
    sid: S.sid ?? '',
    mode: S.mode,
    model: S.model,
    effort: S.effort,
    backend: S.backend,
    handover: !!S.switching,
    context: typeof context === 'string' ? context : '',
    limitedUntil: S.limitedUntil ?? 0,
  };
}

/** Send the settings of cards with scheduled messages that changed since last time. */
function syncCards() {
  for (const S of cards) {
    if (!jobs.some(job => job.cid === S.cid)) continue;
    const settings = cardSettings(S),
      json = JSON.stringify(settings);
    if (synced.get(S.cid) === json) continue;
    synced.set(S.cid, json);
    post('schedule', { op: 'card', cid: S.cid, card: settings }).catch(() => synced.delete(S.cid)); // retried next save
  }
}

/** The time picker's value for a moment: datetime-local wants local time without a zone. */
function localInput(when: Date) {
  const pad = (n: number) => String(n).padStart(2, '0');
  return `${when.getFullYear()}-${pad(when.getMonth() + 1)}-${pad(when.getDate())}T${pad(when.getHours())}:${pad(when.getMinutes())}`;
}

function when(at: number) {
  const date = new Date(at * 1000);
  const sameDay = date.toDateString() === new Date().toDateString();
  return sameDay
    ? date.toLocaleTimeString([], { hour: 'numeric', minute: '2-digit' })
    : date.toLocaleString([], { weekday: 'short', month: 'short', day: 'numeric', hour: 'numeric', minute: '2-digit' });
}

/** Ask for a message and a time, then hand both to the server. */
export function scheduleMessage(S: Session) {
  const dialog = make('dialog', 'prompt schedule-dialog');
  const heading = make('h2', '', 'Schedule a message');
  heading.id = `schedule-${uuid()}`;
  dialog.setAttribute('aria-labelledby', heading.id);
  const form = make('form');
  const text = make('textarea');
  text.value = S.ta.value.trim();
  text.rows = 4;
  text.maxLength = TEXT_CHARS;
  text.required = true;
  text.autofocus = true;
  const at = make('input');
  at.type = 'datetime-local';
  at.required = true;
  at.value = localInput(new Date(Date.now() + 60 * 60 * 1000));
  const error = make('div', 'schedule-error');
  error.setAttribute('role', 'alert');
  const submit = make('button', 'btn primary', 'Schedule');
  submit.type = 'submit';
  const actions = make('div', 'row');
  actions.append(
    button('Cancel', '', () => dialog.close()),
    submit,
  );
  const field = (label: string, input: HTMLElement) => {
    const wrapper = make('label', 'schedule-field');
    wrapper.append(label, input);
    return wrapper;
  };
  form.append(
    make('p', '', `Drawa sends it to “${S.title}” at that time, even with this page closed.`),
    field('Message', text),
    field('Send at', at),
    error,
    actions,
  );
  dialog.append(heading, form);
  dialog.addEventListener('close', () => dialog.remove(), { once: true });
  form.onsubmit = async event => {
    event.preventDefault();
    const message = text.value.trim();
    const seconds = Math.floor(new Date(at.value).getTime() / 1000);
    error.textContent = '';
    if (!message) return void (error.textContent = 'Write the message to send.');
    if (!(seconds > 0)) return void (error.textContent = 'Pick a time.');
    submit.disabled = true;
    try {
      await post('schedule', {
        op: 'add',
        id: uuid(),
        cid: S.cid,
        title: S.title,
        text: message,
        at: seconds,
        card: cardSettings(S),
      });
      synced.set(S.cid, JSON.stringify(cardSettings(S)));
      if (message === S.ta.value.trim()) S.ta.value = '';
      dialog.close();
      void refresh();
    } catch (failure) {
      error.textContent = (failure as Error).message;
    } finally {
      submit.disabled = false;
    }
  };
  document.body.append(dialog);
  dialog.showModal();
}

async function cancel(job: Job) {
  try {
    await post('schedule', { op: 'cancel', id: job.id });
  } catch (failure) {
    toast(`Could not cancel: ${(failure as Error).message}`);
  }
  void refresh();
}

/** A card's list of its scheduled messages, above the message box; hidden when it has none. */
export function addScheduleControls(S: Session) {
  S.card.querySelector('.dock')?.prepend(make('div', 'schedule-list'));
  drawCard(S);
}

function drawCard(S: Session) {
  const list = S.card.querySelector<HTMLElement>('.schedule-list');
  if (!list) return;
  const mine = jobs.filter(job => job.cid === S.cid);
  list.hidden = !mine.length;
  list.replaceChildren(
    ...mine.map(job => {
      const row = make('div', job.error ? 'schedule-row failed' : 'schedule-row');
      const label = make(
        'span',
        'schedule-text',
        job.error ? `Not sent: ${job.error}` : `${when(job.at)} · ${job.text}`,
      );
      label.title = job.text;
      row.append(
        label,
        button('Cancel', '', () => void cancel(job)),
      );
      return row;
    }),
  );
}

/** Re-read the server's list. A job that's gone was sent (or cancelled): reattach so a sent one's reply shows. */
async function refresh() {
  try {
    const before = new Set(jobs.map(job => job.id));
    ({ jobs } = await api<{ jobs: Job[] }>('schedule'));
    const left = new Set(jobs.map(job => job.id));
    if ([...before].some(id => !left.has(id))) attach();
  } catch {
    return; // offline: keep the last list
  }
  cards.forEach(drawCard);
  syncCards();
}

/** Start reading the list once cards are restored, and keep it fresh while the page is open. */
export function startSchedules() {
  void refresh();
  setInterval(refresh, POLL_MS);
  window.addEventListener('focus', refresh);
}

// A card's settings change in many places (mode, model, /clear, a handover); each ends in a save of the layout,
// so syncing from it catches them all. It owns no saved slice: undefined keeps it out of the layout.
persist('scheduleSync', () => void syncCards());

command({
  label: 'Schedule a message',
  group: 'Windows',
  run: () => (cur ? scheduleMessage(cur) : toast('Select a session card first.')),
});
menuSection('Schedule', elements => {
  const session = elements.length === 1 && cards.find(card => card.card === elements[0]);
  return session ? [{ label: 'Schedule a message…', run: () => scheduleMessage(session) }] : [];
});
