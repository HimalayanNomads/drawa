import { post } from '../../lib/api';
import { make, toast } from '../../lib/dom';
import { enhance } from '../../lib/select';
import { ApprovalMode } from '../../types/share';
import { refreshShare, shareState } from './state';

// How guests' edits are decided, picked like a card's permission mode. The server applies it to edits proposed
// from then on; whatever the mode, share.json, the denylist and the base-hash check still decide what can be written.

const MODES: [ApprovalMode, string, string][] = [
  [ApprovalMode.Ask, 'Ask me', 'Every edit waits for you to approve or reject it'],
  [
    ApprovalMode.Auto,
    'Auto (your agent reviews)',
    'Your own agent reviews each edit and writes the ones it calls safe; the rest wait for you. Each review uses your tokens, roughly doubling what an edit costs',
  ],
  [
    ApprovalMode.All,
    'Allow everything',
    'Every edit is written as soon as its checks have run, without asking. Only for guests you trust',
  ],
];

const LAST = 'drawa:share-approval';

/** The mode picked last, for the next time sharing starts (this browser); never Allow everything, as a new card never
 *  starts in it either. */
export function lastApproval() {
  try {
    const mode = localStorage.getItem(LAST);
    return mode === ApprovalMode.Auto ? mode : ApprovalMode.Ask;
  } catch {
    return ApprovalMode.Ask;
  }
}

/** Sharing just started: put back the mode picked last. */
export async function restoreApproval() {
  if (lastApproval() !== ApprovalMode.Ask) await setApproval(lastApproval());
}

async function setApproval(mode: ApprovalMode) {
  try {
    await post('share', { op: 'approval', mode });
    try {
      if (mode === ApprovalMode.All) localStorage.removeItem(LAST);
      else localStorage.setItem(LAST, mode);
    } catch {}
  } catch (error) {
    toast(`Couldn’t change how edits are approved: ${(error as Error).message}`);
  }
  await refreshShare();
}

/** The picker, with a line saying what the picked mode does. */
export function approvalPicker() {
  const section = make('section', 'share-section');
  const select = make('select');
  select.setAttribute('aria-label', 'How guests’ edits are approved');
  for (const [value, label, description] of MODES)
    select.append(Object.assign(new Option(label, value), { title: description }));
  const hint = make('p', 'share-hint');
  const show = (mode: ApprovalMode) => {
    select.dataset.mode = mode; // before .value: the custom dropdown mirrors both when value changes
    select.value = mode;
    const reviewerMissing = mode === ApprovalMode.Auto && shareState?.host.reviewer === false;
    hint.textContent = reviewerMissing
      ? 'No agent here can review edits, so they all wait for you.'
      : (MODES.find(([value]) => value === mode)?.[2] ?? '');
  };
  show(shareState?.host.approval ?? ApprovalMode.Ask);
  select.onchange = () => {
    const mode = select.value as ApprovalMode;
    show(mode);
    void setApproval(mode);
  };
  const row = make('div', 'row share-invite');
  row.append(select);
  section.append(make('h3', '', 'Guests’ edits'), row, hint);
  queueMicrotask(() => enhance(select));
  return section;
}
