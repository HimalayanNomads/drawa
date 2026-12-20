import { button, make, toast, truncate, uuid } from '../../lib/dom';

interface HostTask {
  id: string;
  prompt: string;
  previewUrl?: string;
  runAt?: number;
}

const PROMPT_CHARS = 8_000;

export function hostDialog(title: string, classes: string) {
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
  const parsed = URL.parse(value);
  if (
    !parsed ||
    !['http:', 'https:'].includes(parsed.protocol) ||
    !['localhost', '127.0.0.1', '[::1]'].includes(parsed.hostname) ||
    parsed.username ||
    parsed.password
  )
    throw new Error('Enter a preview URL on localhost, 127.0.0.1 or [::1].');
  return parsed.href;
}

export function editHostTask(title: string, draft: string, send: (task: HostTask) => Promise<void>) {
  const dialog = hostDialog('Continue on host', 'host-run-form');
  const form = make('form');
  const prompt = make('textarea');
  prompt.value = truncate(draft, PROMPT_CHARS);
  prompt.rows = 4;
  prompt.maxLength = PROMPT_CHARS;
  prompt.required = true;
  prompt.autofocus = true;
  const preview = make('input');
  preview.type = 'text';
  preview.inputMode = 'url';
  preview.maxLength = 2048;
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
    make('p', '', `The configured host receives your task and recent conversation text from “${title}”.`),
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
    if (submit.disabled) return;
    const task = prompt.value.trim();
    const runAt = schedule.value ? Math.floor(new Date(schedule.value).getTime() / 1000) : undefined;
    error.textContent = '';
    submit.disabled = true;
    try {
      if (!task) throw new Error('Enter a task for the host.');
      if (runAt !== undefined && !(runAt * 1000 > Date.now())) throw new Error('Choose a time in the future.');
      const previewUrl = preview.value.trim() ? toPreviewURL(preview.value.trim()) : undefined;
      await send({ id, prompt: task, previewUrl, runAt });
      if (dialog.open) dialog.close();
    } catch (failure) {
      const message = (failure as Error).message;
      if (dialog.open) error.textContent = message;
      else toast(message);
    } finally {
      submit.disabled = false;
    }
  };
  dialog.showModal();
}
