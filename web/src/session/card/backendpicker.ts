import { type Agent, agentMeta, installed, type Model, metaNow, title } from '../../lib/agents';
import { make } from '../../lib/dom';
import { enhance } from '../../lib/select';
import { saveSoon } from '../../lib/store';
import type { Session } from '../../types/session';
import { worksElsewhere } from './history';
import { meta } from './session';

type FallbackControl = {
  root: HTMLElement;
  select: HTMLSelectElement;
  status: HTMLElement;
  backend?: string;
  models?: Model[];
  requestedCodexModels?: boolean;
  allowsGuest?: boolean;
};

const controls = new WeakMap<Session, FallbackControl>();
const providerControls = new WeakMap<Session, HTMLSelectElement>();
const modelPrefix = 'model:';
const guestFallback = 'guest';

/** Whether this agent can run the card: a multiplayer card needs one that can work on the host's project, or its copy. */
const canRun = (S: Session, agent: Agent) => !(S.shared && !agent.shared) && !(S.offline && !agent.ownDir);

function standbyBackend(S: Session) {
  if (S.backend !== 'claude' && S.backend !== 'codex') return;
  const agents = installed().filter(agent => canRun(S, agent));
  if (agents.some(agent => agent.name === 'claude') && agents.some(agent => agent.name === 'codex'))
    return S.backend === 'claude' ? 'codex' : 'claude';
}

function modelOption(model: string, label: string, description = '') {
  return Object.assign(make('option', '', label), { value: modelPrefix + model, title: description });
}

/** Choose the starting CLI from the same footer that chooses its model. */
export function providerPicker(S: Session, choose: (backend: string) => void) {
  const root = make('span');
  const select = make('select');
  select.setAttribute('aria-label', 'Agent');
  const agents = installed();
  root.hidden = agents.length < 2;
  select.append(...agents.map(agent => Object.assign(make('option', '', agent.title), { value: agent.name })));
  select.onchange = () => choose(select.value);
  root.append(select);
  providerControls.set(S, select);
  refreshProviderPicker(S);
  enhance(select);
  return root;
}

export function refreshProviderPicker(S: Session) {
  const select = providerControls.get(S);
  if (!select) return;
  if (select.value !== S.backend) select.value = S.backend;
  for (const agent of installed()) {
    const option = [...select.options].find(({ value }) => value === agent.name);
    if (option) option.disabled = !canRun(S, agent);
  }
  const locked = !!(S.sid || S.pending || S.switching || S.segments?.length || (S.gen && !S.gone));
  if (select.disabled !== locked) select.disabled = locked;
  const label = locked ? 'Provider running this conversation' : 'Choose which provider starts this conversation';
  if (select.title !== label) select.title = label;
}

/** The optional model to use when the active provider reaches its usage limit. */
export function fallbackPicker(S: Session): HTMLElement {
  const root = make('span', 'fallbackpicker');
  const select = make('select');
  const status = make('span', 'effortnote');
  status.setAttribute('role', 'status');
  select.setAttribute('aria-label', 'At the usage limit');
  root.append(select, status);
  controls.set(S, { root, select, status });
  select.onchange = () => {
    const backend = standbyBackend(S);
    S.guestFallback = select.value === guestFallback || undefined;
    S.fallback =
      backend && select.value.startsWith(modelPrefix)
        ? { backend, model: select.value.slice(modelPrefix.length) }
        : undefined;
    saveSoon();
    refreshFallbackPicker(S);
  };
  refreshFallbackPicker(S);
  enhance(select);
  return root;
}

let sharing = false;
/** Whether this project is shared: only then can a card fall back to a guest. */
export function offerGuests(on: boolean, cards: Session[]) {
  if (sharing === on) return;
  sharing = on;
  cards.forEach(refreshFallbackPicker);
}

/** Reflect restored preferences, catalog updates and an active backend change. */
export function refreshFallbackPicker(S: Session) {
  const control = controls.get(S);
  if (!control) return;
  const { root, select, status } = control;
  const backend = standbyBackend(S);
  const allowsGuest = !worksElsewhere(S) && (sharing || !!S.guestFallback);
  root.hidden = !backend && !allowsGuest;
  if (root.hidden) return;

  const name = backend ? title(backend) : '';
  const locked = !!(S.pending || S.bg || S.transferring || S.asks.size);
  if (select.disabled !== locked) select.disabled = locked;
  const catalog = backend === 'claude' ? meta.models : backend ? metaNow(backend).models : [];
  const models = catalog.length ? catalog : undefined;
  const selected = S.fallback?.backend === backend ? S.fallback?.model : undefined;
  const value = allowsGuest && S.guestFallback ? guestFallback : selected === undefined ? '' : modelPrefix + selected;
  if (
    control.backend !== backend ||
    control.models !== models ||
    control.allowsGuest !== allowsGuest ||
    select.value !== value
  ) {
    const options = [Object.assign(make('option', '', 'Fallback off'), { value: '' })];
    if (backend) {
      options.push(
        modelOption('', `Fallback · ${backend === 'claude' ? 'Claude' : name}`),
        ...(models ?? [])
          .filter(model => model.value && model.value !== 'default')
          .map(model => modelOption(model.value, `Fallback · ${model.displayName}`, model.description)),
      );
      if (selected && !options.some(option => option.value === value))
        options.push(modelOption(selected, `Fallback · ${selected}`));
    }
    if (allowsGuest)
      options.push(Object.assign(make('option', '', 'Fallback · Hand off to a guest'), { value: guestFallback }));
    select.replaceChildren(...options);
    select.value = value;
    select.title = `Choose what happens when ${title(S.backend)} reaches its usage limit.`;
    Object.assign(control, { backend, models, allowsGuest });
  }

  const until = S.standbyUntil;
  const reset =
    selected === undefined
      ? ''
      : until === 0
        ? `${name} at quota limit. Reset time unavailable.`
        : until && until * 1000 > Date.now()
          ? `${name} quota resets ${new Date(until * 1000).toLocaleString([], {
              month: 'short',
              day: 'numeric',
              hour: 'numeric',
              minute: '2-digit',
            })}`
          : '';
  if (status.textContent !== reset) status.textContent = reset;
  status.hidden = !reset;
  if (backend === 'codex' && !models && !control.requestedCodexModels) {
    control.requestedCodexModels = true;
    void agentMeta(backend).then(() => refreshFallbackPicker(S));
  }
}
