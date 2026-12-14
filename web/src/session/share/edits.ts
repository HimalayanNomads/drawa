import { post } from '../../lib/api';
import { ago, button, make, toast } from '../../lib/dom';
import { unified } from '../../panels/diff';
import { EditState, type ShareEdit } from '../../types/share';
import { refreshShare } from './state';

// A guest's proposed edit, for the host to approve or reject. Nothing reaches the file until Approve; the server
// re-checks the base hash then, so an edit whose file changed meanwhile is bounced, not merged.

const STATE_WORDS: Record<EditState, string> = {
  [EditState.Checking]: 'running checks',
  [EditState.Pending]: 'waiting for you',
  [EditState.Approved]: 'approved',
  [EditState.Rejected]: 'rejected',
  [EditState.Bounced]: 'bounced',
};

/** The edits list: pending ones first and open, decided ones folded underneath. */
export function editsList(edits: ShareEdit[]) {
  const list = make('div', 'share-edits');
  if (!edits.length) {
    list.append(make('p', 'share-empty', 'No proposed edits yet.'));
    return list;
  }
  const open = (edit: ShareEdit) => edit.state === EditState.Pending || edit.state === EditState.Checking;
  for (const edit of [...edits.filter(open), ...edits.filter(edit => !open(edit))]) list.append(editRow(edit));
  return list;
}

function editRow(edit: ShareEdit) {
  const row = make('details', 'share-edit');
  row.dataset.state = edit.state;
  row.open = edit.state === EditState.Pending;
  const summary = make('summary');
  summary.append(
    make('b', '', edit.path),
    make('span', 'share-meta', `${edit.guestName} · ${STATE_WORDS[edit.state]} · ${ago(edit.created)}`),
  );
  row.append(summary);
  if (edit.reason) row.append(make('p', 'share-reason', edit.reason));
  for (const check of edit.checks ?? []) {
    const result = make('details', 'share-check');
    result.dataset.ok = String(check.ok);
    result.append(make('summary', '', `${check.ok ? 'passed' : 'failed'}: ${check.name}`));
    if (check.output) result.append(make('pre', 'share-output', check.output));
    row.append(result);
  }
  row.append(unified(edit.diff));
  if (edit.state === EditState.Pending) {
    const actions = make('div', 'row share-actions');
    actions.append(
      button('Approve and write', 'primary', () => void decide(edit, true)),
      button('Reject', '', () => void decide(edit, false)),
    );
    row.append(actions);
  }
  return row;
}

async function decide(edit: ShareEdit, approve: boolean) {
  try {
    const answer = await post('share', { op: 'decide', proposal: edit.id, approve });
    const decided: ShareEdit = answer.proposal;
    if (approve && decided.state !== EditState.Approved)
      toast(`Not written: ${decided.reason || `the edit was ${decided.state}`}.`);
  } catch (error) {
    toast(`Couldn’t decide on that edit: ${(error as Error).message}`);
  }
  await refreshShare();
}

/** How many edits wait for the host: the toolbar button shows it. */
export const pendingCount = (edits: ShareEdit[] = []) => edits.filter(edit => edit.state === EditState.Pending).length;
