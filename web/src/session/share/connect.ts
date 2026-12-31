import { post } from '../../lib/api';
import { toast } from '../../lib/dom';
import { browserId, ownsServer } from '../../lib/tabs';
import { type InviteCode, ShareTransport } from '../../types/share';
import { decodeCode, encodeCode } from './codes';
import {
  acceptReply,
  answerInvite,
  cancelRelay,
  closeGuestPeer,
  deliver,
  dropAllPeers,
  endAllPeers,
  endPeer,
  guestPeerOpen,
  guestPeerWaiting,
  heldElsewhere,
  offerFor,
  peerReady,
  relayToHost,
} from './rtc';
import { type AskForCode, copyPaste } from './signal';
import { onFeed, onShareChange, refreshShare, shareState } from './state';

// The two ends of connecting: the host invites (a code out, a reply back), the guest joins (a code in, a reply out).
// Transports are tried in order: the WebRTC data channel, then the host's tailnet address. Each failure is
// recorded on the guest's server, so the final error names what was tried and why each one failed.

const TAILNET_AFTER_MS = 120_000; // after the reply code is shown: Tailscale needs no paste, so it's tried by then
const CONNECT_WAIT_MS = 30 * 60_000; // people paste a code when they read it, and an invite is good this long

/** What the dialog shows for one connection being set up: the code to send, and the box to paste the answer in. */
export interface CodeView {
  show: (code: string) => void;
  ask: AskForCode;
}

/** Host: invite one guest, or (`guest`) one already invited whose connection is gone. Resolves once the guest's reply
 *  is in; the channel opens on its own after that. False: no reply will come, they join over Tailscale. */
export async function invite(name: string, role: string, view: CodeView, guest?: string) {
  const made = await post('share', { op: 'invite', name, role, guest });
  const sdp = await offerFor(made.guest, made.token, {
    ready: () => void refreshShare(),
    gone: () => void dropped(made.guest),
  }).catch(async error => {
    if (made.tailnet) return ''; // WebRTC is off in this browser
    if (!guest) await post('share', { op: 'kick', guest: made.guest }).catch(() => {}); // or their name stays taken
    throw error;
  });
  const code: InviteCode = {
    v: 1,
    kind: 'invite',
    project: made.project,
    host: made.host,
    role,
    guest: made.guest,
    token: made.token,
    tailnet: made.tailnet ?? '',
    sdp,
  };
  if (!sdp) {
    view.show(await encodeCode(code));
    return false;
  }
  const reply = await copyPaste(view.show, view.ask).offer(code);
  await acceptReply(made.guest, reply.sdp);
  return true;
}

let waiting: number | undefined;
let tried = { webrtc: false, tailnet: false };

/** Guest: join with a pasted invite. Shows the reply code for the host; falls back to the tailnet if WebRTC fails. */
export async function join(pasted: string, show: (code: string) => void) {
  const code = await decodeCode('invite', pasted);
  await post('share', {
    op: 'join',
    browser: browserId,
    join: { project: code.project, role: code.role, token: code.token, host: code.host, tailnet: code.tailnet },
  });
  tried = { webrtc: false, tailnet: false };
  const failed = (why: string) => void webrtcFailed(why);
  await refreshShare(); // a failure below is this link's
  if (!code.sdp) return webrtcFailed('the host’s browser has WebRTC off');
  const answering = answerInvite(code.sdp, code.token, {
    welcomed: token => {
      clearTimeout(waiting);
      void post('share', { op: 'webrtc', token, browser: browserId }).then(refreshShare, failed);
    },
    failed,
    stalled: () => void tailnetMeanwhile(),
  });
  const sdp = await answering.catch(error => webrtcFailed((error as Error).message)); // WebRTC is off in this browser
  if (!sdp) return;
  await copyPaste(show, () => Promise.reject()).answer({ v: 1, kind: 'reply', guest: code.guest, sdp });
  clearTimeout(waiting);
  waiting = window.setTimeout(() => {
    waiting = window.setTimeout(
      () => failed('no connection within 30 minutes of showing the reply code'),
      CONNECT_WAIT_MS - TAILNET_AFTER_MS,
    );
    void tailnetMeanwhile();
  }, TAILNET_AFTER_MS);
  void refreshShare();
}

/** Browsers call a connection failed after some 15 seconds without an answer, and people paste a code later than that.
 *  So the peer goes on waiting, and an address that needs no answer is tried meanwhile. */
async function tailnetMeanwhile() {
  if (tried.tailnet || !shareState?.guest?.tailnet) return;
  tried.tailnet = true;
  await post('share', { op: 'tailnet' }).catch(() => {});
  await refreshShare();
  if (shareState?.guest?.transport !== ShareTransport.Tailnet) return;
  clearTimeout(waiting);
  closeGuestPeer();
}

async function webrtcFailed(why: string) {
  clearTimeout(waiting);
  if (tried.webrtc || !shareState?.guest) return; // one failure per attempt: a closing channel reports twice
  tried.webrtc = true;
  closeGuestPeer();
  const answer = await post('share', { op: 'failed', kind: 'webrtc', why, browser: browserId }).catch(() => undefined);
  if (answer?.held) {
    tried.webrtc = false; // another browser on this machine has the connection
    return;
  }
  await refreshShare(); // tryTailnet asks whether the link is up: not the connection that has just gone
  await tryTailnet();
}

/** Connect over the host's tailnet address (also the panel's Try Tailscale button). */
export async function tryTailnet() {
  if (tried.tailnet && shareState?.guest?.transport) return;
  tried.tailnet = true;
  if (!shareState?.guest?.tailnet) {
    await post('share', { op: 'failed', kind: 'tailnet', why: 'the host has no tailnet address' }).catch(() => {});
  } else {
    // the server records why the dial failed; the panel shows every failure
    await post('share', { op: 'tailnet' }).catch(() => {});
  }
  await refreshShare();
  if (!shareState?.guest?.transport) toast('Couldn’t connect to the host: see the Multiplayer panel for what failed.');
}

/** A WebRTC guest whose channel this page no longer holds: the server stops counting it as connected. */
const dropped = (guest: string) =>
  post('share', { op: 'dropped', guest, browser: browserId }).then(refreshShare, () => {});

// The data channels live in the page that set them up: after a reload (or with that tab closed) they're gone, while
// both servers still count them. The tab that owns the server sets the record straight, on its first state and now and
// then after it (a tab that's closed or crashes can't be relied on to say so), after asking the other tabs: one that
// took the stream over from the tab holding the channels mustn't drop them.
const RECONCILE_MS = 10_000;
let reconciled = false;
let reconciling = false;
onShareChange(() => {
  if (reconciled || !shareState || !ownsServer()) return;
  reconciled = true;
  void reconcile(shareState);
});
setInterval(() => shareState && ownsServer() && void reconcile(shareState), RECONCILE_MS);

/** Does the server count a connection (or a join under way) that this tab doesn't hold? */
const notHere = ({ guest, host }: NonNullable<typeof shareState>) =>
  (guest?.transport === ShareTransport.WebRTC && !guestPeerOpen()) ||
  (guest && !guest.transport && !guest.ended && !guest.failures?.length && !guestPeerWaiting()) ||
  host.guests?.some(each => each.transport === ShareTransport.WebRTC && !peerReady(each.id));

async function reconcile(state: NonNullable<typeof shareState>) {
  if (reconciling || !notHere(state)) return;
  reconciling = true;
  const elsewhere = await heldElsewhere().finally(() => {
    reconciling = false;
  });
  if (!guestPeerWaiting()) tried = { webrtc: false, tailnet: false }; // it was another tab's attempt, or an earlier one
  if (state.guest?.transport === ShareTransport.WebRTC && !guestPeerOpen() && !elsewhere.guest)
    void webrtcFailed(
      'the page that held the direct connection was closed or reloaded: join with a new invite, or use Tailscale',
    );
  const guest = state.guest;
  if (guest && !guest.transport && !guest.ended && !guest.failures?.length && !guestPeerWaiting() && !elsewhere.joining)
    void webrtcFailed('the page was closed or reloaded before the host pasted the reply code, which ends that attempt');
  for (const guest of state.host.guests ?? [])
    if (guest.transport === ShareTransport.WebRTC && !peerReady(guest.id) && !elsewhere.guests.has(guest.id))
      void dropped(guest.id);
}

export async function leave() {
  clearTimeout(waiting);
  closeGuestPeer();
  await post('share', { op: 'leave' });
  await refreshShare();
}

// Stopping and kicking end the peers after the server has: each guest is told why down its channel first, so its
// page says the host ended its access rather than that the connection dropped.
export async function stopSharing() {
  await post('share', { op: 'stop' });
  endAllPeers('The host stopped sharing.');
  await refreshShare();
}

export async function kick(guest: string) {
  await post('share', { op: 'kick', guest });
  endPeer(guest, 'The host ended your access.');
  await refreshShare();
}

// the guest's server asks this page to carry its agents' calls over the data channel (tailnet ones go direct)
onFeed('relay-cancel', line => cancelRelay(String(line.id)));
onFeed('relay', line => relayToHost(String(line.id), String(line.tool), line.args ?? {}));
// the host's server asks this page to pass an event on to a WebRTC guest
onFeed('deliver', line => deliver(String(line.guest), line.event));
// a guest that's gone (kicked, or the host stopped) loses its peer too (one still being told why is already off the
// list: see endPeer)
onShareChange(() => {
  const host = shareState?.host;
  if (!host?.sharing) return dropAllPeers();
});
