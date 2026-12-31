import { api } from '../../lib/api';
import { toast } from '../../lib/dom';
import { only } from '../../lib/only';
import { onOwner, ownsServer } from '../../lib/tabs';
import type { FeedLine, ShareState } from '../../types/share';
import { restream, streamWith } from '../card/live';

// Multiplayer's page state: what GET /api/share reports, kept fresh by the share feed's lines on the page's one
// event stream (`s=` in its query), which also carries what the page relays (WebRTC calls and events).

export let shareState: ShareState | null = null;
let offset = -1; // feed lines read so far; -1: not reading the feed
let heard = -1; // how far the tab that reads the feed has got, while this one doesn't
let gaps = 0; // in the stream's key, so a gap re-opens it although it still carries the share feed
let skipping = false; // a gap arrived: drop the stream's remaining lines until it re-opens at the fresh offset
let loading: Promise<void> | undefined;
let again = false; // asked for while a read was under way, whose answer may be from before the change

// Only the tab that owns the stream reads the feed. It tells the others how far it got, so the one that takes over
// goes on from there: lines read twice would run guests' calls and send events again.
const readSoFar = typeof BroadcastChannel === 'function' ? new BroadcastChannel('drawa:share-feed') : undefined;
if (readSoFar)
  readSoFar.onmessage = ({ data }: MessageEvent<number>) => {
    if (ownsServer()) return;
    heard = data;
    if (offset >= 0) offset = data;
  };
const moveTo = (line: number) => {
  offset = line;
  if (ownsServer() && line >= 0) readSoFar?.postMessage(line);
};

type FeedHandler = (line: FeedLine) => void;
const handlers = new Map<string, FeedHandler[]>();
const changeListeners: (() => void)[] = [];

/** Run `handler` for each feed line of this type (relay, deliver, takeover, release, kicked). */
export function onFeed(type: string, handler: FeedHandler) {
  handlers.set(type, [...(handlers.get(type) ?? []), handler]);
}

/** Run `listener` whenever the share state was re-read (the panel redraws, the toolbar button shows or hides). */
export const onShareChange = (listener: () => void) => changeListeners.push(listener);

export const hosting = () => !!shareState?.host.sharing;
export const joined = () => !!shareState?.guest;
/** Guests connected to this host right now (invited ones that never connected are left out). */
export const connectedGuests = () => (shareState?.host.guests ?? []).filter(guest => guest.transport);

/** Re-read the state; lines that arrive meanwhile wait for one more read, not one each. */
export function refreshShare() {
  if (only) return Promise.resolve(); // a window's own tab isn't a second multiplayer page: the canvas tab answers
  if (loading) {
    again = true;
    return loading;
  }
  loading = readUntilCurrent().finally(() => {
    loading = undefined;
  });
  return loading;
}

async function readUntilCurrent() {
  do {
    again = false;
    await readState();
  } while (again);
}

function readState() {
  return api<ShareState>('share')
    .then(state => {
      const wasReading = offset >= 0;
      shareState = state;
      const reading = state.host.sharing || !!state.guest;
      if (!wasReading && reading) moveTo(heard >= 0 ? heard : state.feed); // only what no page has read yet: older lines were for an earlier one
      if (!reading) offset = heard = -1;
      if (wasReading !== reading) restream();
      changeListeners.forEach(listener => listener());
    })
    .catch(error => toast(`Multiplayer: ${(error as Error).message}`));
}

// the tab that had the stream until now may have started sharing or joined since this one last looked
onOwner(on => on && void refreshShare());

streamWith({
  key: () => (offset >= 0 ? `share${gaps}` : ''),
  query: () => {
    skipping = false;
    return offset >= 0 ? `s=${offset}` : '';
  },
  take: message => {
    if (message._s !== 1 || offset < 0 || skipping) return;
    if (message.type === 'gap') {
      // the server restarted or this page fell behind: what was missed can't be replayed safely (a relayed call
      // would run twice), so start again from the state as it is
      skipping = true;
      gaps++;
      offset = heard = -1;
      void refreshShare().then(() => handlers.get('gap')?.forEach(handler => handler(message)));
      return;
    }
    moveTo(offset + 1);
    if (message.type === 'state' || message.type === 'guest') void refreshShare();
    handlers.get(message.type)?.forEach(handler => handler(message));
  },
});
