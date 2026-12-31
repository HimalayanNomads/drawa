import { post } from '../../lib/api';
import { ago, button, copyButton, ICON, iconButton, LUCIDE, make, notice, toast } from '../../lib/dom';
import { command } from '../../lib/keys';
import { enhance } from '../../lib/select';
import { type ShareGuest, ShareTransport } from '../../types/share';
import { worksElsewhere } from '../card/history';
import { hostDialog } from '../card/remoteForm';
import { cur } from '../card/session';
import { approvalPicker, forgetPickers, prunePickers } from './approval';
import { type CodeView, invite, join, kick, leave, stopSharing, tryTailnet } from './connect';
import { editsList, pendingCount } from './edits';
import { handBack, handOff, hostCard, openOffline } from './handoff';
import { guestPeerWaiting } from './rtc';
import { hosting, joined, onShareChange, refreshShare, shareState } from './state';

// The Multiplayer panel: start sharing and invite guests, or join someone's project. Its live part (guests,
// edits, connection state) redraws from the share state; forms and codes being exchanged stay put meanwhile.

let dialog: HTMLDialogElement | undefined;
let live: HTMLElement | undefined;
let mode = '';
let toolbarButton: HTMLButtonElement | undefined;
let toolbarCount: HTMLElement | undefined;
// the reply code a guest sends back: it must outlive the panel turning from "join" to "joined" while it waits
let joinFlow: HTMLElement | undefined;
let inviteFlow: HTMLElement | undefined; // where the host's invite codes show

const TRANSPORT_WORDS: Record<ShareTransport, string> = {
  [ShareTransport.None]: 'invited, not connected',
  [ShareTransport.WebRTC]: 'direct (WebRTC)',
  [ShareTransport.Tailnet]: 'Tailscale',
};

export async function openShare() {
  await refreshShare();
  if (!shareState || dialog?.open) return; // (opened twice in a row: both waited for the state)
  const own = hostDialog('Multiplayer', 'share-dialog');
  dialog = own;
  mode = '';
  offline = undefined;
  dialog.addEventListener('close', () => {
    if (dialog !== own) return; // this comes after the closing, and it may be open again by then
    dialog = live = undefined; // codes being exchanged stay: the reply comes minutes later, by chat
    mode = '';
    forgetPickers();
  });
  draw();
  dialog.showModal();
}

/** What a click started: said if it fails (a guest you kicked may still be there), and the panel shows how things are. */
const orSay = (work: Promise<unknown>) =>
  void work.catch(error => toast(`That didn’t work: ${(error as Error).message}. Try again.`)).then(refreshShare);

function draw() {
  if (!dialog || !shareState) return;
  const now = hosting() ? 'host' : joined() ? 'guest' : 'idle';
  if (now !== mode) {
    mode = now;
    dialog.querySelectorAll(':scope > :not(h2)').forEach(child => child.remove());
    live = make('div', 'share-live');
    const forms = now === 'host' ? hostForms() : now === 'guest' ? (joinFlow ? [joinFlow] : []) : idleForms();
    dialog.append(...forms, live);
    const actions = make('div', 'row');
    if (now === 'host') actions.append(button('Stop sharing', '', () => orSay(stopSharing())));
    if (now === 'guest') actions.append(button('Leave', '', () => orSay(leave())));
    actions.append(button('Close', '', () => dialog?.close()));
    dialog.append(actions);
  }
  if (shareState.guest?.transport || (shareState.guest?.failures?.length && !guestPeerWaiting()))
    joinFlow?.replaceChildren(); // connected, or given up: the reply code is done
  const at = keepPlace(live!);
  live!.replaceChildren(...(now === 'host' ? hostLive() : now === 'guest' ? guestLive() : []));
  at();
}

/** Where you were in what's drawn again (a diff scrolled halfway, the focus), put back by the returned function for
 *  the parts that are still there: taking an element out of the page forgets both. */
function keepPlace(el: HTMLElement) {
  const focused = document.activeElement;
  const scrolled = [...el.querySelectorAll('*')]
    .filter(each => each.scrollTop || each.scrollLeft)
    .map(each => [each, each.scrollTop, each.scrollLeft] as const);
  return () => {
    for (const [each, top, left] of scrolled) if (each.isConnected) each.scrollTo(left, top);
    if (focused instanceof HTMLElement && el.contains(focused)) focused.focus({ preventScroll: true });
  };
}

/* ---------- before sharing or joining ---------- */

function idleForms() {
  inviteFlow = undefined;
  const share = make('section', 'share-section');
  share.append(
    make('h3', '', 'Share this project'),
    make(
      'p',
      'share-hint',
      'Teammates’ agents work on your files through your Drawa: reads, searches and git, edits you approve, and ' +
        'commands named in .drawa/share.json. Nothing syncs and no server holds your code.',
    ),
  );
  if (shareState?.trusted) share.append(button('Start sharing', 'primary', () => void start()));
  else
    share.append(
      make('p', 'share-error', 'Only a project you trust can be shared: its share.json sets what guests may do.'),
    );
  const joining = make('section', 'share-section');
  const pasted = make('textarea', 'share-code');
  pasted.rows = 3;
  pasted.placeholder = 'Paste the invite code (drawa-invite.…)';
  joinFlow = make('div', 'share-flow');
  const flow = joinFlow;
  const go = button('Join', 'primary', () => void joinFrom(pasted.value, flow));
  joining.append(make('h3', '', 'Join a shared project'), pasted, go, flow);
  return [share, joining, offlineWorks(false)];
}

async function start() {
  try {
    await post('share', { op: 'start' });
  } catch (error) {
    toast(`Couldn’t start sharing: ${(error as Error).message}`);
  }
  await refreshShare();
}

async function joinFrom(pasted: string, flow: HTMLElement) {
  try {
    await join(pasted, code =>
      showCode(flow, code, 'Send this reply code back to the host. It connects once they paste it.'),
    );
  } catch (error) {
    toast(`Couldn’t join: ${(error as Error).message}`);
  }
}

/** A code to send to the other person, with a copy button. */
function showCode(flow: HTMLElement, code: string, hint: string) {
  const box = make('textarea', 'share-code');
  box.readOnly = true;
  box.rows = 3;
  box.value = code;
  const row = make('div', 'row');
  row.append(
    copyButton(() => code, 'Copy code'),
    make('span', 'share-hint', hint),
  );
  flow.replaceChildren(row, box);
  return flow;
}

/* ---------- hosting ---------- */

function hostForms() {
  const form = make('section', 'share-section');
  const name = make('input');
  name.placeholder = 'Their name';
  name.maxLength = 40;
  const role = make('select');
  for (const each of shareState?.host.roles ?? []) role.append(new Option(each, each));
  role.value = (shareState?.host.roles ?? []).includes('editor') ? 'editor' : role.value;
  inviteFlow ??= make('div', 'share-flow');
  const fields = make('div', 'row share-invite');
  fields.append(
    name,
    role,
    button('Make invite code', 'primary', () => void makeInvite(name.value, role.value)),
  );
  form.append(make('h3', '', 'Invite a teammate'), fields, inviteFlow);
  queueMicrotask(() => enhance(role));
  return [form];
}

/** `guest`: someone already invited, who comes back as themselves. */
async function makeInvite(name: string, role: string, guest?: string) {
  if (!name.trim()) return toast('Give the guest a name: it’s how their edits and calls are labelled.');
  // a box each: another guest's reply may still be on its way. Finished ones go, and so does this guest's older code
  inviteFlow?.querySelectorAll<HTMLElement>(':scope > div').forEach(box => {
    if (box.dataset.done || (guest && box.dataset.name === name.trim())) box.remove();
  });
  const flow = make('div');
  flow.dataset.name = name.trim();
  inviteFlow?.append(flow);
  const reply = make('textarea', 'share-code');
  reply.rows = 3;
  reply.placeholder = 'Paste their reply code (drawa-reply.…)';
  try {
    const view: CodeView = {
      show: code => {
        showCode(flow, code, `Send this to ${name.trim()} by any chat. It holds a one-time key: send it only to them.`);
        flow.append(reply);
        flow.scrollIntoView({ block: 'nearest' });
      },
      ask: read =>
        new Promise(resolve => {
          const wrong = (error: Error) => toast(error.message);
          flow.append(button('Connect', 'primary', () => void read(reply.value).then(resolve, wrong)));
        }),
    };
    if (!(await invite(name, role, view, guest))) {
      reply.remove();
      flow.append(
        make('p', 'share-hint', 'This browser has WebRTC off, so they join over Tailscale: there’s no reply to paste.'),
      );
      flow.dataset.done = '1';
      return void refreshShare();
    }
    flow.replaceChildren(
      make('p', 'share-hint', `Reply accepted: ${name} shows as connected below once the link is up.`),
    );
    flow.dataset.done = '1';
  } catch (error) {
    flow.replaceChildren(make('p', 'share-error', `Invite failed: ${(error as Error).message}`));
    flow.dataset.done = '1';
  }
  await refreshShare();
}

function hostLive() {
  const host = shareState!.host;
  const facts = make('p', 'share-hint');
  facts.textContent = [
    `Sharing ${host.name}.`,
    host.tailnet ? `Tailscale address ${host.tailnet}.` : 'Not on a tailnet: direct connections only.',
    host.sandbox
      ? `Named commands run in ${host.sandbox}.`
      : host.sandboxError
        ? `The sandbox (bubblewrap) doesn’t work on this machine, so named commands and checks are off: ${host.sandboxError}`
        : 'No sandbox found (bubblewrap or sandbox-exec): named commands and checks are off.',
  ].join(' ');
  const guests = make('section', 'share-section');
  guests.append(make('h3', '', 'Guests'));
  const list = host.guests ?? [];
  if (!list.length) guests.append(make('p', 'share-empty', 'No one yet: make an invite code above.'));
  prunePickers(list);
  list.forEach((guest, index) => guests.append(guestRow(guest, index, list)));
  if (host.active) guests.append(button('Take the work back', 'primary', () => void handBack()));
  const edits = make('section', 'share-section');
  edits.append(make('h3', '', 'Proposed edits'), editsList(host.proposals ?? []));
  const broken = host.configError
    ? [
        make(
          'p',
          'share-error',
          `Your change to the sharing rules isn’t in force, the earlier rules are: ${host.configError}`,
        ),
      ]
    : [];
  return [...broken, facts, guests, edits];
}

function guestRow(guest: ShareGuest, index: number, list: ShareGuest[]) {
  const row = make('div', 'share-guest');
  row.dataset.state = guest.transport ? 'connected' : 'invited';
  const holds = shareState?.host.active === guest.id;
  const about = make('div', 'share-about');
  about.append(
    make('b', '', guest.name),
    make(
      'span',
      'share-meta',
      `${guest.role} · ${TRANSPORT_WORDS[guest.transport]} · ${guest.calls} calls${guest.seen ? ` · seen ${ago(guest.seen)}` : ''}${holds ? ' · has the work' : ''}`,
    ),
  );
  const move = (by: number) => {
    const ids = list.map(each => each.id);
    ids.splice(index, 1);
    ids.splice(index + by, 0, guest.id);
    orSay(post('share', { op: 'order', guests: ids }));
  };
  const tools = make('div', 'row share-tools');
  if (index > 0) tools.append(iconButton(ICON.up, 'Earlier in the handoff order', () => move(-1)));
  if (index < list.length - 1)
    tools.append(iconButton(ICON.up, 'Later in the handoff order', () => move(1), 'share-down'));
  tools.append(approvalPicker(guest));
  if (guest.transport && !holds)
    tools.append(button('Hand off', '', () => void handOff(cur && !worksElsewhere(cur) ? cur : undefined, guest)));
  // gone: a page that reloaded, or a tailnet guest who stopped asking for events (every 25s while there)
  if (!guest.transport || (guest.transport === ShareTransport.Tailnet && Date.now() / 1000 - guest.seen > 90))
    tools.append(button('New code', '', () => void makeInvite(guest.name, guest.role, guest.id)));
  tools.append(button('Kick', '', () => orSay(kick(guest.id))));
  row.append(about, tools);
  return row;
}

/* ---------- joined ---------- */

function guestLive() {
  const guest = shareState!.guest!;
  // a Tailscale try can fail while the reply code still waits for the host to paste it
  const failed = !guest.transport && !guest.ended && !guestPeerWaiting() && !!guest.failures?.length;
  const facts = make('p', 'share-hint');
  facts.textContent = guest.ended
    ? `${guest.ended} Leave, then join with a new code to work on ${guest.project} again.`
    : guest.transport
      ? `Joined ${guest.project} as ${guest.role}, over ${TRANSPORT_WORDS[guest.transport]}.`
      : failed
        ? `Not connected to ${guest.project}. Leave, then join with a new code from the host (New code, on your row in their panel).`
        : `Joining ${guest.project} as ${guest.role}…`;
  const parts: HTMLElement[] = [facts];
  if (failed) {
    const failures = make('ul', 'share-error');
    for (const failure of guest.failures ?? []) failures.append(make('li', '', failure));
    parts.push(make('p', 'share-error', 'What failed:'), failures);
  }
  const auto = make('label', 'share-check-row');
  const box = make('input');
  box.type = 'checkbox';
  box.checked = guest.autoAccept;
  box.onchange = () => orSay(post('share', { op: 'auto', on: box.checked }));
  auto.append(box, 'Take over automatically when the host hands work to me');
  parts.push(auto);
  const actions = make('div', 'row share-tools');
  if (guest.transport)
    actions.append(
      button('New session on their project', 'primary', () => {
        dialog?.close(); // the new card is what they came for
        void hostCard().catch(error => toast((error as Error).message));
      }),
    );
  else if (guest.tailnet && !guest.ended) actions.append(button('Try Tailscale now', '', () => void tryTailnet()));
  if (actions.childElementCount) parts.push(actions);
  if (guest.holding) parts.push(make('p', 'share-hint', 'You hold the host’s work right now.'));
  parts.push(offlineWorks(!!guest.transport));
  return parts;
}

interface OfflineWork {
  id: string;
  card: string;
  project: string;
  dir: string;
  created: number;
}

const sendingBack = new Set<string>(); // offline works on their way: the panel redraws its buttons meanwhile

/** Offline handoffs taken on this machine: carried on here, and once connected again, sent back as proposals. */
let offline: { connected: boolean; box: HTMLElement } | undefined; // drawn again only when it can have changed
function offlineWorks(connected: boolean) {
  if (offline?.connected === connected) return offline.box;
  const box = make('div', 'share-offline');
  offline = { connected, box };
  void post('share', { op: 'offline-list' })
    .then(({ works }: { works: OfflineWork[] }) => {
      if (!works?.length) return;
      box.append(make('p', 'share-hint', 'Work you took offline:'));
      for (const work of works) {
        const row = make('div', 'row share-tools');
        const send = button('Send changes back', '', async () => {
          if (sendingBack.has(work.id)) return;
          sendingBack.add(work.id);
          send.disabled = true;
          try {
            const { sent, deleted, byHand } = await post('share', { op: 'offline-return', id: work.id });
            const gone = deleted?.length ? ` Delete by hand on the host: ${deleted.join(', ')}.` : '';
            if (byHand?.length) {
              const told = notice(
                `Changed, but edits can’t carry them (binary or empty files, text that isn’t UTF-8, links, repositories, the executable bit): ${byHand.join(', ')}. Pass them on another way.`,
                button('OK', '', () => told.remove()),
              );
            }
            toast(
              sent?.length
                ? `Sending ${sent.length} file${sent.length === 1 ? '' : 's'} to the host. You’ll hear about any it doesn’t take.${gone}`
                : `Nothing new to send from that copy.${gone}`,
            );
          } catch (error) {
            toast((error as Error).message);
          } finally {
            sendingBack.delete(work.id);
            offline = undefined;
            draw();
          }
        });
        send.disabled = sendingBack.has(work.id);
        const open = button('Open', '', () => {
          dialog?.close();
          void openOffline(work).catch(error => toast((error as Error).message));
        });
        row.append(make('span', '', `${work.project} · ${ago(work.created)}`), open);
        if (connected) row.append(send);
        box.append(row);
      }
    })
    .catch(() => {});
  return box;
}

/* ---------- toolbar and commands ---------- */

/** The toolbar button: shown while sharing or joined, with the count of edits waiting for you. */
export function startShare(toolbarTail: HTMLElement) {
  toolbarButton = make('button', 'btn share-btn');
  toolbarButton.innerHTML = LUCIDE.users;
  toolbarButton.title = 'Multiplayer: guests, handoffs and proposed edits';
  toolbarButton.setAttribute('aria-label', 'Multiplayer');
  toolbarButton.onclick = () => void openShare();
  toolbarCount = toolbarButton.appendChild(make('span', 'share-count'));
  toolbarButton.hidden = true;
  toolbarTail.append(toolbarButton);
  void refreshShare();
}

onShareChange(() => {
  draw();
  if (!toolbarButton) return;
  toolbarButton.hidden = !hosting() && !joined();
  const waiting = pendingCount(shareState?.host.proposals);
  toolbarCount!.textContent = waiting ? String(waiting) : '';
  toolbarButton.title = waiting
    ? `Multiplayer: ${waiting} proposed edit${waiting > 1 ? 's' : ''} waiting for you`
    : 'Multiplayer: guests, handoffs and proposed edits';
});

command({ label: 'Multiplayer: share or join a project', group: 'Windows', run: () => void openShare() });
