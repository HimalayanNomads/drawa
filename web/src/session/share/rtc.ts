import { post } from '../../lib/api';
import type { ChannelFrame } from '../../types/share';

// The WebRTC transport: a data channel between the host's page and a guest's, end-to-end encrypted by DTLS, its
// fingerprints exchanged in the invite and reply codes. Public STUN only, no TURN: two machines behind NATs that
// can't punch through fail, and the guest falls back to the tailnet. The pages only relay: the host's checks every
// call with its server (op hello, op call), so the guard runs there as for any other guest.

const ICE: RTCIceServer[] = [{ urls: 'stun:stun.l.google.com:19302' }];
const FRAME = 16_000; // characters per message: under every browser's data channel limit
const GATHER_MS = 6_000;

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

interface HostPeer {
  pc: RTCPeerConnection;
  channel: RTCDataChannel;
  token: string;
  ready: boolean; // the guest's hello checked out
}
const hostPeers = new Map<string, HostPeer>(); // by guest id

/** What the host's page does when a guest's peer comes up (its hello checked out) or goes (failed, closed). */
export interface PeerEvents {
  ready: () => void;
  gone: () => void;
}

/** Make the offer for a new invite. */
export async function offerFor(guest: string, token: string, events: PeerEvents) {
  hostPeers.get(guest)?.pc.close();
  const pc = new RTCPeerConnection({ iceServers: ICE });
  const channel = pc.createDataChannel('drawa', { ordered: true });
  const peer: HostPeer = { pc, channel, token, ready: false };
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
      // code for a token only this page holds, so the code is spent
      const fresh = frame.hello === peer.token && !peer.ready;
      const answer = fresh ? await post('share', { op: 'hello', token: frame.hello }).catch(() => null) : null;
      if (!answer || typeof answer.token !== 'string') {
        sendFrame(channel, { refused: 'The host didn’t accept this invite (it may have expired or been revoked).' });
        pc.close();
        return;
      }
      peer.token = answer.token;
      peer.ready = true;
      sendFrame(channel, { welcome: { project: answer.project, role: answer.role } });
      events.ready();
      return;
    }
    if (frame.call && peer.ready) {
      const whole = take(frame.call, frame);
      if (whole !== null) void relayCall(peer, frame.call, whole);
    }
  };
  pc.onconnectionstatechange = () => {
    if ((pc.connectionState === 'failed' || pc.connectionState === 'closed') && peer.ready) {
      peer.ready = false;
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

/** Run a guest's call through the server's guard, streaming its chunks back down the channel as they come. */
async function relayCall(peer: HostPeer, id: string, whole: string) {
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
    const text = `The host couldn’t run that call: ${(error as Error).message}`;
    sendLong(peer.channel, { answer: id }, `${JSON.stringify({ text, error: true, done: true })}\n`);
  }
}

/** Forward a host event to a WebRTC guest (the feed's "deliver" lines). Tailnet guests read theirs directly. */
export function deliver(guest: string, event: unknown) {
  const peer = hostPeers.get(guest);
  if (peer?.ready) sendFrame(peer.channel, { event });
}

export function dropPeer(guest: string) {
  hostPeers.get(guest)?.pc.close();
  hostPeers.delete(guest);
}

export const peerReady = (guest: string) => !!hostPeers.get(guest)?.ready;

export function dropAllPeers() {
  for (const guest of [...hostPeers.keys()]) dropPeer(guest);
}

/* ---------- the guest's side: one peer to the host ---------- */

let guestPeer: { pc: RTCPeerConnection; channel?: RTCDataChannel } | undefined;

export interface GuestCallbacks {
  welcomed: () => void; // the host accepted the token: calls can go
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
        callbacks.welcomed();
      } else if (frame.refused) callbacks.failed(frame.refused);
      else if (frame.event) void post('share', { op: 'event', event: frame.event }).catch(() => {});
      else if (frame.answer) {
        const whole = take(frame.answer, frame);
        if (whole !== null) void answered(frame.answer, whole);
      }
    };
  };
  pc.onconnectionstatechange = () => {
    if (guestPeer !== peer) return;
    if (pc.connectionState === 'failed') callbacks.failed('no direct route between the two machines (NAT, no TURN)');
    if (pc.connectionState === 'disconnected' && welcomed) callbacks.failed('the connection dropped');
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
  return post('share', { op: 'answer', id, chunks }).catch(() => {});
}

/** Send one of this Drawa's agents' calls to the host (the feed's "relay" lines). */
export function relayToHost(id: string, tool: string, args: unknown) {
  const channel = guestPeer?.channel;
  if (!channel || channel.readyState !== 'open') {
    const text = 'The connection to the host is down: reconnect in the Multiplayer panel.';
    void answered(id, `${JSON.stringify({ text, error: true, done: true })}\n`);
    return;
  }
  sendLong(channel, { call: id }, JSON.stringify({ tool, args }));
}

export const guestPeerOpen = () => guestPeer?.channel?.readyState === 'open';

export function closeGuestPeer() {
  guestPeer?.pc.close();
  guestPeer = undefined;
}
