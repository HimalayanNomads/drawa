import { post } from '../../lib/api';
import { make, toast } from '../../lib/dom';
import { enhance } from '../../lib/select';
import { ApprovalMode, type ShareGuest } from '../../types/share';
import { refreshShare, shareState } from './state';

// How one guest's edits are decided, picked on their row like a card's permission mode: one teammate's edits can be
// written straight away while another's wait. The server applies it to that guest's edits proposed from then on;
// whatever the mode, share.json, the denylist and the base-hash check still decide what can be written.

const MODES: [ApprovalMode, string, string][] = [
  [ApprovalMode.Ask, 'Ask me', 'Every edit waits for you to approve or reject it'],
  [
    ApprovalMode.Auto,
    'Auto review',
    'Your own Claude Code reviews each edit, with no tools, and writes the ones it calls safe; the rest wait for you. Each review uses your tokens, roughly doubling what an edit costs',
  ],
  [
    ApprovalMode.All,
    'Allow everything',
    'Every edit is written as soon as its checks pass, without asking. Only for someone you trust',
  ],
];

interface Picker {
  wrap: HTMLElement;
  select: HTMLSelectElement;
}

// The panel redraws its guest rows on every state change (a guest's call count ticks while they work): each guest
// keeps one picker across redraws, so an open menu isn't torn down under the pointer.
const pickers = new Map<string, Picker>();

/** The dialog closed: its pickers go with it. */
export const forgetPickers = () => pickers.clear();

/** The picker for one guest's row. */
export function approvalPicker(guest: ShareGuest) {
  let picker = pickers.get(guest.id);
  if (!picker) {
    const select = make('select');
    select.setAttribute('aria-label', `How ${guest.name}’s edits are approved`);
    for (const [value, label, description] of MODES)
      select.append(Object.assign(new Option(label, value), { title: description }));
    select.onchange = () => void setApproval(guest, select.value as ApprovalMode);
    const wrap = make('span', 'share-approval');
    wrap.append(make('span', 'share-meta', 'Edits'), select);
    picker = { wrap, select };
    pickers.set(guest.id, picker);
    queueMicrotask(() => enhance(select));
  }
  const auto = picker.select.querySelector<HTMLOptionElement>(`option[value="${ApprovalMode.Auto}"]`)!;
  auto.disabled = shareState?.host.reviewer === false;
  if (auto.disabled) auto.title = 'Auto review needs Claude Code installed here: it reviews with no tools';
  show(picker.select, guest.approval ?? ApprovalMode.Ask);
  return picker.wrap;
}

/** Forget pickers of guests who left. */
export function prunePickers(guests: ShareGuest[]) {
  const ids = new Set(guests.map(guest => guest.id));
  for (const id of pickers.keys()) if (!ids.has(id)) pickers.delete(id);
}

function show(select: HTMLSelectElement, mode: ApprovalMode) {
  if (select.value === mode && select.dataset.mode === mode) return;
  select.dataset.mode = mode; // before .value: the custom dropdown mirrors both when value changes
  select.value = mode;
}

async function setApproval(guest: ShareGuest, mode: ApprovalMode) {
  try {
    await post('share', { op: 'approval', guest: guest.id, mode });
  } catch (error) {
    toast(`Couldn’t change how ${guest.name}’s edits are approved: ${(error as Error).message}`);
  }
  await refreshShare();
}
