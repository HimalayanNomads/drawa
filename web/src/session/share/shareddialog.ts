import { winTitle } from '../../canvas/core/window';
import { button, make, toast } from '../../lib/dom';
import { enhance } from '../../lib/select';
import { SharedOp, SharedRight, SharedSide } from '../../types/shared';
import { hostDialog } from '../card/remoteForm';
import { sync, unshare } from './sharedwin';
import { refreshShare, shareState } from './state';

// Who can see a shared window: each guest's right on it (none, view or edit), set by the host. A guest whose role
// can't write files can only view; the host's server refuses more.

const WORDS: Record<SharedRight, string> = {
  [SharedRight.None]: 'No access',
  [SharedRight.View]: 'View',
  [SharedRight.Edit]: 'Edit',
};

export async function openRights(el: HTMLElement) {
  const id = el.dataset.id ?? '';
  const module = await sync();
  await Promise.all([refreshShare(), module.whenCreated(id)]);
  const [listing] = await module.request(SharedSide.Host, [{ op: SharedOp.List }]).catch(() => []);
  const listed = listing?.windows?.find(info => info.win === id);
  if (!listed)
    // showing everyone as "No access" could be wrong
    return void toast(`Couldn’t read who can see “${winTitle(el)}”. Is sharing on? Try again in a moment.`);
  const members = listed.members ?? {};
  const dialog = hostDialog(`Share “${winTitle(el)}”`, 'share-dialog');
  dialog.append(
    make(
      'p',
      'share-hint',
      'Everyone you add sees its text change as it’s typed, and editors write in it with you. Where it sits on ' +
        'their canvas, and how big, is up to them.',
    ),
  );
  const guests = shareState?.host.guests ?? [];
  if (!guests.length) dialog.append(make('p', 'share-empty', 'No guests yet: invite someone in Multiplayer first.'));
  for (const guest of guests) {
    const row = make('div', 'share-guest');
    const about = make('div', 'share-about');
    about.append(
      make('b', '', guest.name),
      make('span', 'share-meta', guest.transport ? guest.role : `${guest.role} · not connected`),
    );
    const pick = make('select');
    pick.setAttribute('aria-label', `${guest.name}’s access to this window`);
    for (const right of [SharedRight.None, SharedRight.View, SharedRight.Edit])
      pick.append(new Option(WORDS[right], right));
    pick.value = members[guest.name] ?? SharedRight.None;
    pick.onchange = async () => {
      const right = pick.value as SharedRight;
      const [reply] = await module
        .request(SharedSide.Host, [{ op: SharedOp.Rights, win: id, member: guest.name, right }])
        .catch(error => [{ op: SharedOp.Rights, win: id, error: (error as Error).message }]);
      if (reply?.error) {
        toast(`Couldn’t change ${guest.name}’s access: ${reply.error}`);
        pick.value = members[guest.name] ?? SharedRight.None;
      } else members[guest.name] = right;
    };
    row.append(about, pick);
    dialog.append(row);
    enhance(pick);
  }
  const actions = make('div', 'row');
  actions.append(
    button('Stop sharing this window', '', () => {
      dialog.close();
      void unshare(el);
    }),
    button('Done', 'primary', () => dialog.close()),
  );
  dialog.append(actions);
  dialog.showModal();
}
