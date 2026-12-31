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

/** How one guest's edits are decided, like a card's permission mode. */
export enum ApprovalMode {
  Ask = 'ask',
  Auto = 'auto', // the host's own agent reviews each edit, writes the safe ones, leaves the rest for the host
  All = 'all', // every edit is written once its checks have run
}

/** What the host's agent made of an edit, in Auto. */
export enum ReviewState {
  Running = 'reviewing',
  Safe = 'safe',
  Flagged = 'flagged',
  Failed = 'failed',
}

/** Who approved an edit. */
export enum ApprovedBy {
  Host = 'host',
  Reviewer = 'reviewer',
  All = 'all',
}

export interface ShareGuest {
  id: string;
  name: string;
  role: string;
  transport: ShareTransport;
  joined: number;
  seen: number;
  calls: number;
  approval: ApprovalMode; // how this guest's edits are decided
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
  diff: string; // empty in the state: the row that shows it asks for it
  state: EditState;
  reason?: string;
  checks?: EditCheck[];
  created: number;
  decided?: number;
  by?: ApprovedBy;
  review?: ReviewState;
  reviewNote?: string;
  leadsTo?: string; // the file approving writes, when path is a link to it
  steers?: boolean; // it changes what the host's agents, CI or build do
}

/** One line of the share feed: its type, and what that type carries. */
// biome-ignore lint/suspicious/noExplicitAny: each type's own fields, read where it's handled
export type FeedLine = Record<string, any>;

export interface HostState {
  sharing: boolean;
  name?: string;
  guests?: ShareGuest[];
  proposals?: ShareEdit[];
  active?: string; // the guest holding the work after a handoff
  returning?: string; // the guest asked for their progress on it, which hasn't come yet
  roles?: string[];
  commands?: string[];
  checks?: string[];
  sandbox?: string; // '' when named commands can't run here
  sandboxError?: string; // why the one that's installed doesn't work
  tailnet?: string;
  configError?: string; // why the latest share.json isn't in force ('' when it is)
  returned?: FeedLine[] | null; // conversations guests gave back, until you've dealt with each
  reviewer?: boolean; // an agent here can review edits (Auto)
}

export interface GuestState {
  project: string;
  host: string; // the host's id: cards and offline copies belong to one
  role: string;
  transport: ShareTransport;
  tailnet: boolean; // the invite offered a tailnet address
  autoAccept: boolean;
  failures: string[] | null;
  ended?: string; // why the host ended it ('': it didn't)
  cards: string[];
  holding: boolean;
  card: string; // the card that took the host's work over
  pending?: FeedLine | null; // a takeover or release not dealt with yet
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
  host: string; // names the host's project on their machine, the same in every invite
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
  welcome?: { project: string; role: string; token?: string }; // token: replaces the spent invite code
  refused?: string;
  call?: string; // guest -> host: a call id; tool and args in `data` (JSON) across frames
  answer?: string; // host -> guest: the call it answers; chunks in `data` (NDJSON) across frames
  event?: unknown; // host -> guest: one host event
  told?: number; // guest -> host: the decision (its seq) the guest's agent will hear of
  cancel?: string; // guest -> host: the call whose agent stopped waiting
  data?: string;
  last?: boolean;
}
