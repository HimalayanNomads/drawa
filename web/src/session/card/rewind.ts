// Undo a turn: the button on a message you sent puts back the project files its turn changed, from the snapshot the
// server took before the message went to the agent (POST /api/rewind, internal/checkpoint). Files changed again since
// (by a later turn, another session or you) are left as they are. The conversation itself stays as it was.
import { who } from '../../lib/agents';
import { post } from '../../lib/api';
import { confirmBox, ICON, iconButton, toast } from '../../lib/dom';
import type { Session } from '../../types/session';

interface RewindFile {
  path: string;
  change: 'added' | 'modified' | 'deleted';
  stale: boolean;
}

/** Give a sent message's bubble its undo button (once; needs the uuid the message was sent with). */
export function rewindButton(S: Session, bubble: HTMLElement) {
  if (!bubble.dataset.uuid || bubble.querySelector(':scope > .rewind')) return;
  bubble.append(iconButton(ICON.undo, 'Undo the file changes from this message', () => rewind(S, bubble), 'rewind'));
}

/** Names for a list of files: the first few, then how many more. */
function names(paths: string[], most = 6) {
  const shown = paths.slice(0, most).join(', ');
  return paths.length > most ? `${shown} and ${paths.length - most} more` : shown;
}

const plural = (n: number, one: string) => `${n} ${one}${n === 1 ? '' : 's'}`;

/** Why a rewind call failed, in the server's words. */
function why(e: unknown) {
  return (e as { body?: { error?: string } }).body?.error ?? ((e as Error).message || 'Undo failed.');
}

async function rewind(S: Session, bubble: HTMLElement) {
  if (bubble.dataset.state === 'rewinding') return;
  bubble.dataset.state = 'rewinding';
  try {
    const ids = { cid: S.cid, uuid: bubble.dataset.uuid };
    const { files } = (await post('rewind', ids)) as { files: RewindFile[] };
    const back = files.filter(f => !f.stale),
      left = files.filter(f => f.stale);
    if (!files.length) return toast('That message’s turn changed no files.');
    if (!back.length) return toast('Every file that turn changed was changed again since, so it’s left as it is.');
    const made = back.filter(f => f.change === 'added').length;
    const was = back.length === 1 ? 'it was' : 'they were',
      list = names(back.map(f => f.path));
    let body = `Puts back ${plural(back.length, 'file')} as ${was} before this message: ${list}.`;
    if (made) body += ` ${made === 1 ? 'One was' : `${made} were`} made in that turn and will be deleted.`;
    if (left.length) body += ` Left as they are, since they changed again after: ${names(left.map(f => f.path))}.`;
    body += ` The conversation stays as it is, so tell ${who(S.backend)} if it should know.`;
    if (!(await confirmBox('Undo this turn’s file changes?', body, 'Undo changes'))) return;
    const r = (await post('rewind', { ...ids, apply: true })) as { restored: string[] | null; left: string[] | null };
    bubble.querySelector(':scope > .rewind')?.remove();
    const kept = r.left?.length ?? 0;
    toast(`Put back ${plural(r.restored?.length ?? 0, 'file')}.${kept ? ` Left ${kept} that changed again.` : ''}`);
  } catch (e) {
    toast(why(e));
  } finally {
    delete bubble.dataset.state;
  }
}
