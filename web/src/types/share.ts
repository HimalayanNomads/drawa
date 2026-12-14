// Multiplayer (internal/share on the server): what GET /api/share reports and what rides its feed.

export enum ShareTransport {
  None = '',
  WebRTC = 'webrtc',
  Tailnet = 'tailnet',
}

export enum EditState {
  Checking = 'checking',
  Pending = 'pending',
  Approved = 'approved',
  Rejected = 'rejected',
  Bounced = 'bounced',
}

export interface ShareGuest {
  id: string;
  name: string;
  role: string;
  transport: ShareTransport;
  joined: number;
  seen: number;
  calls: number;
}

export interface EditCheck {
  name: string;
  ok: boolean;
  output?: string;
}

export interface ShareEdit {
  id: string;
  guest: string;
  guestName: string;
  path: string;
  baseHash: string;
  diff: string;
  state: EditState;
  reason?: string;
  checks?: EditCheck[];
  created: number;
  decided?: number;
}

export interface HostState {
  sharing: boolean;
  name?: string;
  guests?: ShareGuest[];
  proposals?: ShareEdit[];
  active?: string; // the guest holding the work after a handoff
  roles?: string[];
  commands?: string[];
  checks?: string[];
  sandbox?: string; // '' when named commands can't run here
  tailnet?: string;
}

export interface GuestState {
  project: string;
  role: string;
  transport: ShareTransport;
  tailnet: boolean; // the invite offered a tailnet address
  autoAccept: boolean;
  failures: string[] | null;
  cards: string[];
  holding: boolean;
}

export interface ShareState {
  feed: number;
  trusted: boolean;
  host: HostState;
  guest: GuestState | null;
}

/** An invite code's content: everything a guest's Drawa needs to reach the host. */
export interface InviteCode {
  v: 1;
  kind: 'invite';
  project: string;
  role: string;
  guest: string; // the host's id for this guest: its reply code names it
  token: string;
  tailnet: string; // the host's tailnet address, '' when it has none
  sdp: string; // the WebRTC offer, ICE candidates included
}

/** A reply code: the guest's WebRTC answer, back to the host by the same route as the invite. */
export interface ReplyCode {
  v: 1;
  kind: 'reply';
  guest: string;
  sdp: string;
}

/** One frame on a data channel. A call or an answer longer than a frame goes in several (`part`, `last`). */
export interface ChannelFrame {
  hello?: string; // guest -> host, first: the token from the invite
  welcome?: { project: string; role: string };
  refused?: string;
  call?: string; // guest -> host: a call id; tool and args in `data` (JSON) across frames
  answer?: string; // host -> guest: the call it answers; chunks in `data` (NDJSON) across frames
  event?: unknown; // host -> guest: one host event
  data?: string;
  last?: boolean;
}
