import { post } from '../../lib/api';
import { ago, button, make, toast } from '../../lib/dom';
import { unified } from '../../panels/diff';
import { ApprovedBy, EditState, ReviewState, type ShareEdit } from '../../types/share';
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

const BY_WORDS: Record<ApprovedBy, string> = {
  [ApprovedBy.Host]: 'approved',
  [ApprovedBy.Reviewer]: 'approved by your agent',
  [ApprovedBy.All]: 'approved automatically',
};

const REVIEW_WORDS: Record<ReviewState, string> = {
  [ReviewState.Running]: 'Your agent is reviewing this edit…',
  [ReviewState.Safe]: 'Your agent called it safe',
  [ReviewState.Flagged]: 'Your agent wants you to look',
  [ReviewState.Failed]: 'Your agent couldn’t review it',
};

const stateWords = (edit: ShareEdit) =>
  edit.state === EditState.Approved && edit.by ? BY_WORDS[edit.by] : STATE_WORDS[edit.state];

/** The edits list: pending ones first and open, oldest at the top so a new one never moves the others; decided ones
 *  (newest first) folded underneath. */
export function editsList(edits: ShareEdit[]) {
  const list = make('div', 'share-edits');
  for (const id of [...diffs.keys(), ...rows.keys()])
    if (!edits.some(edit => edit.id === id)) {
      diffs.delete(id);
      rows.delete(id);
    }
  if (!edits.length) {
    list.append(make('p', 'share-empty', 'No proposed edits yet.'));
    return list;
  }
  const open = (edit: ShareEdit) => edit.state === EditState.Pending || edit.state === EditState.Checking;
  for (const edit of [...edits.filter(open).reverse(), ...edits.filter(edit => !open(edit))]) list.append(rowFor(edit));
  return list;
}

const rows = new Map<string, { of: string; row: HTMLElement }>(); // by edit, kept while it's the same: you may be reading it
function rowFor(edit: ShareEdit) {
  const of = JSON.stringify(edit);
  const had = rows.get(edit.id);
  if (had?.of === of) {
    had.row.querySelector('.share-meta')!.textContent = meta(edit);
    return had.row;
  }
  const row = editRow(edit);
  rows.set(edit.id, { of, row });
  return row;
}
const meta = (edit: ShareEdit) => `${edit.guestName} · ${stateWords(edit)} · ${ago(edit.created)}`;

function editRow(edit: ShareEdit) {
  const row = make('details', 'share-edit');
  row.dataset.state = edit.state;
  row.open = edit.state === EditState.Pending;
  const summary = make('summary');
  summary.append(
    make('b', '', visible(edit.leadsTo ? `${edit.path} → ${edit.leadsTo}` : edit.path)),
    make('span', 'share-meta', meta(edit)),
  );
  row.append(summary);
  if (edit.steers && edit.state === EditState.Pending)
    row.append(make('p', 'share-reason', 'This changes what your agents, CI or build do.'));
  if (edit.reason) row.append(make('p', 'share-reason', edit.reason));
  if (edit.review) {
    // the reviewer's reason is the host's own agent's words about the diff, shown as plain text
    const review = make(
      'p',
      'share-review',
      REVIEW_WORDS[edit.review] + (edit.reviewNote ? `: ${edit.reviewNote}` : ''),
    );
    review.dataset.review = edit.review;
    row.append(review);
  }
  for (const check of edit.checks ?? []) {
    const result = make('details', 'share-check');
    result.dataset.ok = String(check.ok);
    result.append(make('summary', '', `${check.ok ? 'passed' : 'failed'}: ${check.name}`));
    if (check.output) result.append(make('pre', 'share-output', check.output));
    row.append(result);
  }
  const diff = make('div');
  const show = () => {
    const text = diffs.get(edit.id);
    if (text !== undefined) return diff.replaceChildren(unified(visible(text)));
    diff.replaceChildren(make('p', 'share-hint', 'Loading the diff…'));
    post('share', { op: 'edit', proposal: edit.id })
      .then(answer => {
        diffs.set(edit.id, answer.proposal.diff);
        show();
      })
      .catch(error =>
        diff.replaceChildren(
          make('p', 'share-error', `Couldn’t load it: ${(error as Error).message}`),
          button('Try again', '', show),
        ),
      );
  };
  if (row.open) show();
  else row.addEventListener('toggle', show, { once: true });
  row.append(diff);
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

const diffs = new Map<string, string>(); // by edit: it never changes, and the list is drawn again on every change

/** Direction controls written out: with them a line can show as something else than what it says. */
const visible = (text: string) =>
  text.replace(
    /[\u061c\u200e\u200f\u202a-\u202e\u2066-\u2069]/g,
    char => `⟨U+${char.charCodeAt(0).toString(16).toUpperCase().padStart(4, '0')}⟩`,
  );

const MOVED_MS = 700;
let deciding = false;

async function decide(edit: ShareEdit, approve: boolean) {
  // the next edit slides under the pointer once this one is decided: a double click must not decide that one too
  if (deciding) return;
  deciding = true;
  try {
    const answer = await post('share', { op: 'decide', proposal: edit.id, approve });
    const decided: ShareEdit = answer.proposal;
    if (approve && decided.state !== EditState.Approved)
      toast(`Not written: ${decided.reason || `the edit was ${decided.state}`}.`);
  } catch (error) {
    toast(`Couldn’t decide on that edit: ${(error as Error).message}`);
  }
  await refreshShare();
  setTimeout(() => {
    deciding = false;
  }, MOVED_MS);
}

/** How many edits wait for the host: the toolbar button shows it. */
export const pendingCount = (edits: ShareEdit[] = []) => edits.filter(edit => edit.state === EditState.Pending).length;
