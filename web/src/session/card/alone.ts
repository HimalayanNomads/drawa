// A session that's also open in its own browser tab (canvas/core/onlywindow.ts) is two cards showing one conversation.
// The conversation itself needs no telling, since both read it from the server; what does is a card closed, cleared or
// given other settings in one of them, so the other follows. The canvas tab saves it. This module imports nothing from
// the card side, so it can be used while that side is still loading; saved.ts takes the news.
import type { Session } from '../../types/session';

/** A card's settings that the layout keeps. */
export type CardSettings = Pick<
  Session,
  'title' | 'backend' | 'mode' | 'model' | 'effort' | 'fallback' | 'guestFallback'
>;
export type CardNews = { cid: string } & (
  | { ended: 'closed' | 'cleared' }
  | { backend: string; settings: Partial<CardSettings> } // backend: the agent they're for; settings: the ones that changed
);

const channel = new BroadcastChannel('drawa:card');
/** Tell the card's other tab, if there is one. */
export const tellOtherTab = (news: CardNews) => channel.postMessage(news);
/** `take` runs for what the other tab tells. */
export const onCardNews = (take: (news: CardNews) => void) => {
  channel.onmessage = event => take(event.data);
};
