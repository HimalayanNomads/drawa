// When a card's conversation ends here: the card is closed, or /clear starts a new one in it. A module of its own,
// importing nothing from the card or composer side, because the composer's modules register at load while
// session.ts, which imports them, is still loading: a listener list defined in session.ts isn't there yet.
import type { Session } from '../../types/session';

type GoneListener = (S: Session) => void;
const listeners: GoneListener[] = [];

/** `fn` runs when a card's conversation ends here. Whatever still works for it (the microphone, a reply being read
 *  aloud) stops then. */
export const onConversationGone = (fn: GoneListener) => void listeners.push(fn);

/** The card's conversation ended: tell everyone who listens (session.ts, on close and /clear). */
export const conversationGone = (S: Session) => {
  for (const fn of listeners) fn(S);
};
