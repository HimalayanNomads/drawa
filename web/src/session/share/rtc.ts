import { post } from '../../lib/api';
import { browserId } from '../../lib/tabs';
import type { ChannelFrame } from '../../types/share';
import { relaySlots } from './slots';

// The WebRTC transport: a data channel between the host's page and a guest's, end-to-end encrypted by DTLS, its
// fingerprints exchanged in the invite and reply codes. Public STUN only, no TURN: two machines behind NATs that
// can't punch through fail, and the guest falls back to the tailnet. The pages only relay: the host's checks every
// call with its server (op hello, op call), so the guard runs there as for any other guest.

const ICE: RTCIceServer[] = [{ urls: 'stun:stun.l.google.com:19302' }];
const FRAME = 16_000; // characters per message: under every browser's data channel limit
const GATHER_MS = 6_000;
// Guests' calls relayed at once. Each holds a fetch to /api/share until it ends (a named command can run for many
// minutes), and the browser allows ~6 connections to the host's server, one of them /api/events: past this many,
// calls wait here, so the host's own requests (Approve among them) always find a connection.
const MAX_RELAYS = 3;
const BUS_WAIT_MS = 1_000; // how long a tab waits for another tab to say it holds a peer

/* ---------- tabs ---------- */

// The data channels live in the tab that set them up, but the server's feed (deliver an event, relay a call) reaches
// whichever tab owns the event stream now (lib/tabs.ts): another Drawa tab can take that over. So tabs pass those
// lines on to each other, and a tab asks the others before it counts a peer as gone.
type BusMessage =
  | { kind: 'deliver'; guest: string; event: unknown }
  | { kind: 'relay'; id: string; tool: string; args: unknown }
  | { kind: 'relayed'; id: string }
  | { kind: 'cancel'; id: string }
  | { kind: 'who'; ask: string }
  | { kind: 'holding'; ask: string; guests: string[]; guest: boolean; joining?: boolean };
const bus = typeof BroadcastChannel === 'function' ? new BroadcastChannel('drawa:share') : undefined;
const busWaiters = new Map<string, (message: BusMessage) => void>();
const busSend = (message: BusMessage) => bus?.postMessage(message);

/** Ask the other tabs something and collect their answers for BUS_WAIT_MS. */
function busAsk<T extends BusMessage>(key: string, ask: BusMessage, until?: (answer: T) => boolean) {
  return new Promise<T[]>(done => {
    const answers: T[] = [];
    const finish = () => {
      busWaiters.delete(key);
      clearTimeout(timer);
      done(answers);
    };
    const timer = setTimeout(finish, bus ? BUS_WAIT_MS : 0);
    busWaiters.set(key, message => {
      answers.push(message as T);
      if (until?.(message as T)) finish();
    });
    busSend(ask);
  });
}

if (bus)
  bus.onmessage = ({ data }: MessageEvent<BusMessage>) => {
    switch (data.kind) {
      case 'deliver':
        if (hostPeers.get(data.guest)?.ready) deliver(data.guest, data.event);
        break;
      case 'relay':
        if (guestPeerOpen()) {
          busSend({ kind: 'relayed', id: data.id });
          void relayToHost(data.id, data.tool, data.args);
        }
        break;
      case 'cancel':
        if (guestPeerOpen()) cancelRelay(data.id);
        break;
      case 'who':
        busSend({
          kind: 'holding',
          ask: data.ask,
          guests: [...hostPeers].filter(([, peer]) => peer.ready).map(([guest]) => guest),
          guest: guestPeerOpen(),
          joining: guestPeerWaiting(),
        });
        break;
      case 'relayed':
        busWaiters.get(`relay:${data.id}`)?.(data);
        break;
      case 'holding':
        busWaiters.get(`who:${data.ask}`)?.(data);
        break;
    }
  };

/** Which peers another tab of this Drawa holds open: the WebRTC guests it carries, and whether it has the host. */
export async function heldElsewhere() {
  const ask = Math.random().toString(36).slice(2);
  const answers = await busAsk<Extract<BusMessage, { kind: 'holding' }>>(`who:${ask}`, { kind: 'who', ask });
  return {
    guests: new Set(answers.flatMap(answer => answer.guests)),
    guest: answers.some(answer => answer.guest),
    joining: answers.some(answer => answer.joining),
  };
}

/** Wait until the ICE candidates are all in the local description (they go in the code; no trickle). */
function gathered(pc: RTCPeerConnection) {
  if (pc.iceGatheringState === 'complete') return Promise.resolve();
  return new Promise<void>(done => {
    const timer = setTimeout(done, GATHER_MS); // a slow STUN answer: what's gathered so far may still connect
    pc.addEventListener('icegatheringstatechange', () => {
      if (pc.iceGatheringState === 'complete') {
        clearTimeout(timer);
        done();
      }
    });
  });
}

function sendFrame(channel: RTCDataChannel, frame: ChannelFrame) {
  if (channel.readyState === 'open') channel.send(JSON.stringify(frame));
}

/** Send long data in FRAME-sized pieces under one header (`call` or `answer`); the last piece says so. */
function sendLong(channel: RTCDataChannel, head: Pick<ChannelFrame, 'call' | 'answer'>, data: string) {
  for (let at = 0; at < data.length; at += FRAME) sendFrame(channel, { ...head, data: data.slice(at, at + FRAME) });
  sendFrame(channel, { ...head, data: '', last: true });
}

/** Reassembles pieces of calls or answers by id. */
function assembler() {
  const parts = new Map<string, string>();
  return (id: string, frame: ChannelFrame) => {
    const so = (parts.get(id) ?? '') + (frame.data ?? '');
    if (!frame.last) {
      if (so.length > 4_000_000)
        parts.delete(id); // a runaway peer doesn't fill memory
      else parts.set(id, so);
      return null;
    }
    parts.delete(id);
    return so;
  };
}

/* ---------- the host's side: one peer per invited guest ---------- */

const DROPPED_MS = 15_000; // disconnected this long: it isn't coming back

interface HostPeer {
  pc: RTCPeerConnection;
  channel: RTCDataChannel;
  token: string;
  ready: boolean; // the guest's hello checked out
  early?: unknown[]; // events that come while the server checks it: it counts the guest as connected already
  calls: Map<string, AbortController>; // running or waiting for a slot: stopped when the guest stops them, or goes
}
const hostPeers = new Map<string, HostPeer>(); // by guest id

/** What the host's page does when a guest's peer comes up (its hello checked out) or goes (failed, closed). */
export interface PeerEvents {
  ready: () => void;
  gone: () => void;
}

/** Make the offer for a new invite. */
export async function offerFor(guest: string, token: string, events: PeerEvents) {
  dropPeer(guest);
  const pc = new RTCPeerConnection({ iceServers: ICE });
  const channel = pc.createDataChannel('drawa', { ordered: true });
  const peer: HostPeer = { pc, channel, token, ready: false, calls: new Map() };
  hostPeers.set(guest, peer);
  const take = assembler();
  channel.onmessage = async event => {
    let frame: ChannelFrame;
    try {
      frame = JSON.parse(String(event.data));
    } catch {
      return;
    }
    if (frame.hello !== undefined) {
      // the guest proves it holds this invite's code; the server says whether it's (still) a guest and swaps the
      // code for a token only this page and that guest hold, so the code is spent
      const fresh = frame.hello === peer.token && !peer.ready;
      if (fresh) peer.early = [];
      const answer = fresh
        ? await post('share', { op: 'hello', token: frame.hello, browser: browserId }).catch(() => null)
        : null;
      if (!answer || typeof answer.token !== 'string') {
        sendFrame(channel, { refused: 'The host didn’t accept this invite (it may have expired or been revoked).' });
        pc.close();
        return;
      }
      peer.token = answer.token;
      peer.ready = true;
      sendFrame(channel, { welcome: { project: answer.project, role: answer.role, token: answer.token } });
      // back with a new code: what they'd otherwise have missed (the work they hold, a decision)
      for (const event of Array.isArray(answer.held) ? answer.held : []) deliver(guest, event);
      for (const event of peer.early ?? []) deliver(guest, event); // (one that's in both is dropped by its number)
      peer.early = undefined;
      events.ready();
      return;
    }
    if (frame.told && peer.ready) return void post('share', { op: 'told', guest, seq: frame.told }).catch(() => {});
    if (frame.cancel) return peer.calls.get(frame.cancel)?.abort();
    if (frame.call && peer.ready) {
      const id = frame.call;
      const whole = take(id, frame);
      // shared windows' batches are short (bounded on the server) and must not wait behind a long named command
      if (whole === null) return;
      peer.calls.set(id, new AbortController());
      void (
        toolOf(whole) === 'shared'
          ? relayCall(peer, id, whole)
          : relaySlot(toolOf(whole))(() => relayCall(peer, id, whole))
      ).finally(() => peer.calls.delete(id));
    }
  };
  channel.onclose = () => stopCalls(peer);
  pc.onconnectionstatechange = () => {
    if ((pc.connectionState === 'failed' || pc.connectionState === 'closed') && peer.ready) {
      peer.ready = false;
      stopCalls(peer);
      events.gone();
    }
  };
  await pc.setLocalDescription(await pc.createOffer());
  await gathered(pc);
  return pc.localDescription!.sdp;
}

/** The guest's reply arrived: finish the connection. */
export async function acceptReply(guest: string, sdp: string) {
  const peer = hostPeers.get(guest);
  if (!peer) throw new Error('That invite is no longer open on this page: make a new one.');
  await peer.pc.setRemoteDescription({ type: 'answer', sdp });
}

const toolOf = (whole: string): string | undefined => {
  try {
    return JSON.parse(whole)?.tool;
  } catch {
    return undefined;
  }
};

const relaySlot = relaySlots(MAX_RELAYS);

const stopCalls = (peer: HostPeer) => {
  for (const call of peer.calls.values()) call.abort();
};

/** Run a guest's call through the server's guard, streaming its chunks back down the channel as they come. */
async function relayCall(peer: HostPeer, id: string, whole: string) {
  const stop = peer.calls.get(id)?.signal;
  if (stop?.aborted) return;
  let request: { tool?: string; args?: unknown };
  try {
    request = JSON.parse(whole);
  } catch {
    return sendLong(peer.channel, { answer: id }, `${JSON.stringify({ text: 'bad call', error: true, done: true })}\n`);
  }
  try {
    const response = await fetch('/api/share', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ op: 'call', token: peer.token, tool: request.tool, args: request.args }),
      signal: stop,
    });
    if (!response.ok || !response.body) throw new Error(`the host’s server answered ${response.status}`);
    const reader = response.body.getReader();
    const decoder = new TextDecoder();
    for (;;) {
      const { done, value } = await reader.read();
      if (done) break;
      const text = decoder.decode(value, { stream: true });
      for (let at = 0; at < text.length; at += FRAME)
        sendFrame(peer.channel, { answer: id, data: text.slice(at, at + FRAME) });
    }
    sendFrame(peer.channel, { answer: id, data: '', last: true });
  } catch (error) {
    if (stop?.aborted) return;
    const text = `The host couldn’t run that call: ${(error as Error).message}`;
    // (on a line of its own: part of one may have gone out already)
    sendLong(peer.channel, { answer: id }, `\n${JSON.stringify({ text, error: true, done: true })}\n`);
  }
}

/** Forward a host event to a WebRTC guest (the feed's "deliver" lines), or to the tab that holds its peer. Tailnet
 * guests read theirs directly. A "kicked" event closes the peer once it has gone out. */
export function deliver(guest: string, event: unknown) {
  const peer = hostPeers.get(guest);
  if (peer?.early && !peer.ready) return void peer.early.push(event);
  if (!peer?.ready) return busSend({ kind: 'deliver', guest, event });
  sendFrame(peer.channel, { event });
  if ((event as { type?: string } | null)?.type === 'kicked') dropWhenSent(guest);
}

/** End a guest's peer: tell it why down its channel first, so its page says so rather than that the line dropped. */
export function endPeer(guest: string, reason: string) {
  if (!hostPeers.get(guest)?.ready) return dropPeer(guest);
  deliver(guest, { type: 'kicked', reason });
}

/** endPeer for every guest (the host stopped sharing). */
export function endAllPeers(reason: string) {
  for (const guest of [...hostPeers.keys()]) endPeer(guest, reason);
}

/** Close a guest's peer once what was sent down its channel has left (or after 2s). It leaves the list at once, so
 * nothing else (dropAllPeers, a new invite for the same guest) closes it before that. */
function dropWhenSent(guest: string) {
  const peer = hostPeers.get(guest);
  if (!peer) return;
  hostPeers.delete(guest);
  const until = Date.now() + 2_000;
  const check = () => {
    if (peer.channel.bufferedAmount === 0 || Date.now() > until) closePeer(peer);
    else setTimeout(check, 50);
  };
  setTimeout(check, 50);
}

function closePeer(peer: HostPeer) {
  stopCalls(peer);
  peer.pc.close();
}

export function dropPeer(guest: string) {
  const peer = hostPeers.get(guest);
  if (peer) closePeer(peer);
  hostPeers.delete(guest);
}

export const peerReady = (guest: string) => !!hostPeers.get(guest)?.ready;

export function dropAllPeers() {
  for (const guest of [...hostPeers.keys()]) dropPeer(guest);
}

/* ---------- the guest's side: one peer to the host ---------- */

let guestPeer: { pc: RTCPeerConnection; channel?: RTCDataChannel } | undefined;

export interface GuestCallbacks {
  welcomed: (token: string) => void; // the host took the invite code and gave this token for it: calls can go
  stalled: () => void; // no route yet, and the host may not have pasted the reply: it can still come up
  failed: (why: string) => void; // ICE failed, the host refused, or the channel closed
}

/** Answer an invite's offer; returns the reply's SDP. The channel opens once the host pastes the reply. */
export async function answerInvite(offer: string, token: string, callbacks: GuestCallbacks) {
  closeGuestPeer();
  const pc = new RTCPeerConnection({ iceServers: ICE });
  const peer: { pc: RTCPeerConnection; channel?: RTCDataChannel } = { pc };
  guestPeer = peer;
  const take = assembler();
  let welcomed = false;
  let events: Promise<unknown> = Promise.resolve();
  pc.ondatachannel = event => {
    const channel = (peer.channel = event.channel);
    channel.onopen = () => sendFrame(channel, { hello: token });
    channel.onclose = () => guestPeer === peer && callbacks.failed('the data channel closed');
    channel.onmessage = message => {
      let frame: ChannelFrame;
      try {
        frame = JSON.parse(String(message.data));
      } catch {
        return;
      }
      if (frame.welcome) {
        welcomed = true;
        callbacks.welcomed(frame.welcome.token ?? '');
      } else if (frame.refused) callbacks.failed(frame.refused);
      else if (frame.event) {
        const event = frame.event; // one after the other: a takeover must not overtake the release sent before it
        const { type, seq } = frame.event as { type?: string; seq?: number };
        events = events
          .then(() => post('share', { op: 'event', event }))
          .then(() => type === 'proposal' && seq && sendFrame(channel, { told: seq }))
          .catch(() => {});
        // the host ended this guest's access: the channel closing next is no failure to fall back to Tailscale over
        if (type === 'kicked') closeGuestPeer();
      } else if (frame.answer) {
        const whole = take(frame.answer, frame);
        if (whole !== null) void answered(frame.answer, whole);
      }
    };
  };
  let dropping: number | undefined;
  pc.onconnectionstatechange = () => {
    clearTimeout(dropping);
    if (guestPeer !== peer) return;
    if (pc.connectionState === 'failed')
      if (welcomed) callbacks.failed('no direct route between the two machines (NAT, no TURN)');
      else callbacks.stalled();
    // a few lost packets (another Wi-Fi access point) read as disconnected too, and mostly come back by themselves
    if (pc.connectionState === 'disconnected' && welcomed)
      dropping = window.setTimeout(() => guestPeer === peer && callbacks.failed('the connection dropped'), DROPPED_MS);
  };
  await pc.setRemoteDescription({ type: 'offer', sdp: offer });
  await pc.setLocalDescription(await pc.createAnswer());
  await gathered(pc);
  return pc.localDescription!.sdp;
}

/** Hand the server back a call's answer, its NDJSON lines parsed into chunks. */
function answered(id: string, ndjson: string) {
  const chunks = ndjson
    .split('\n')
    .filter(Boolean)
    .flatMap(line => {
      try {
        return [JSON.parse(line)];
      } catch {
        return [];
      }
    });
  return post('share', { op: 'answer', id, chunks, browser: browserId }).catch(() => {});
}

const relayed = new Set<string>(); // ponytail: ids for the page's lifetime, a few bytes a call

/** Send one of this Drawa's agents' calls to the host (the feed's "relay" lines), from this tab or the one that
 * holds the connection. */
export async function relayToHost(id: string, tool: string, args: unknown) {
  const channel = guestPeer?.channel;
  if (channel?.readyState === 'open') {
    if (relayed.has(id)) return; // a tab that just took over the feed can read a line again: a call runs once
    relayed.add(id);
    return sendLong(channel, { call: id }, JSON.stringify({ tool, args }));
  }
  const taken = await busAsk(`relay:${id}`, { kind: 'relay', id, tool, args }, () => true);
  if (taken.length) return;
  const text = 'The connection to the host is down: reconnect in the Multiplayer panel.';
  void answered(id, `${JSON.stringify({ text, error: true, done: true })}\n`);
}

/** The agent stopped waiting for a call: the host stops running it. */
export function cancelRelay(id: string) {
  if (!guestPeerOpen()) return busSend({ kind: 'cancel', id });
  if (relayed.has(id)) sendFrame(guestPeer!.channel!, { cancel: id });
}

/** Waiting for the host to paste this page's reply code, or connected. */
export const guestPeerWaiting = () => !!guestPeer;

export const guestPeerOpen = () => guestPeer?.channel?.readyState === 'open';

export function closeGuestPeer() {
  guestPeer?.pc.close();
  guestPeer = undefined;
}
