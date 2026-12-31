// Shared windows (docs/shared-canvas.md): their rights, the frames a page sends the host and the events it hears.

/** A member's right on a shared window. */
export enum SharedRight {
  None = '',
  View = 'view',
  Edit = 'edit',
}

/** How a change was made: what the sender's page says, a label and not proof. */
export enum SharedVia {
  Hand = 'hand',
  Agent = 'agent',
}

/** Which end of multiplayer a shared window belongs to on this Drawa: one it hosts, or one from the host it joined. */
export enum SharedSide {
  Host = 'host',
  Guest = 'guest',
}

/** What a shared window's copy is doing, as its `data-state`. */
export enum SharedState {
  Live = 'live',
  Stale = 'stale', // behind the host, or cut off: read-only until it catches up
  Unshared = 'unshared', // the host's own window while it isn't sharing
}

/** One frame in a batch to the host (`POST /api/share {op: 'shared'}`). */
export enum SharedOp {
  List = 'list',
  Create = 'create',
  Rights = 'rights',
  Remove = 'remove',
  Fetch = 'fetch',
  Update = 'update',
  Presence = 'presence',
  Hash = 'hash',
}

/** Events about shared windows on the share feed. */
export enum SharedEvent {
  Update = 'su',
  Presence = 'sp',
  Hash = 'sh',
  Member = 'sm', // a right was given or changed (to the member only)
  Removed = 'sx',
}

export interface SharedUpdate {
  n: number;
  by: string;
  via: SharedVia;
  data: string; // base64 of a Yjs update
}

export interface SharedFrame {
  op: SharedOp;
  win?: string;
  base?: number;
  after?: number;
  n?: number;
  data?: string;
  hash?: string;
  title?: string;
  member?: string;
  right?: SharedRight;
  via?: SharedVia;
}

export interface SharedInfo {
  win: string;
  title: string;
  owner: string;
  right: SharedRight;
  n: number;
  members?: Record<string, SharedRight>; // only for the window's owner
}

export interface SharedReply {
  op: SharedOp;
  win: string;
  error?: string;
  n?: number;
  exists?: boolean;
  latest?: number;
  reset?: boolean;
  more?: boolean;
  updates?: SharedUpdate[];
  windows?: SharedInfo[];
}

/** One member's presence in a window, as its page sends it (`c`: its Yjs client id). The name comes from the host. */
export interface SharedPresence {
  c: number;
  cursor?: unknown; // y-codemirror's { anchor, head }, as relative positions
  gone?: boolean;
}

/** A shared window as the layout saves it; the host's own also keep their content (IndexedDB, `shared:<id>`). */
export interface SavedShared {
  id: string;
  title: string;
  side: SharedSide;
  rect: {
    x: number;
    y: number;
    w: number;
    h: number;
  };
}
