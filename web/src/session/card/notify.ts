// Count unread events in the tab title and send system notifications while you're away. Completion alerts follow
// Settings: a toast while you're here, a system notification while away, or neither; attention alerts stay on.

import { watched } from '../../canvas/core/items';
import { centerOn } from '../../canvas/core/placement';
import { who } from '../../lib/agents';
import { button, iconButton, LUCIDE, make, notice, project } from '../../lib/dom';
import { prefs } from '../../lib/prefs';
import { CompletionMode } from '../../types/prefs';
import { type Session, SessionStopReason } from '../../types/session';
import { cur, focus } from './session';

const COMPLETION_NOTICE_TIMEOUT_MS = 3000;

let unread = 0;
/** Are you looking elsewhere (another tab or app)? */
const isAway = () => document.hidden || !document.hasFocus();
/** Show the unread count in the tab's title. */
const updateTitle = () => {
  document.title = `${unread ? `(${unread}) ` : ''}${project.name} · Drawa`;
};

/** Ask for notification permission once ever, from a user action (sending a message). Dismissing the browser's
 *  prompt (neither allow nor block) leaves permission 'default', so a plain permission check would ask again on
 *  every message; the localStorage flag remembers we already asked. */
const ASKED_KEY = 'drawa:notify:asked';
/** Ask for notification permission once ever, from a user action (the browser forgets a dismissed prompt). */
export function askPermission() {
  if (!('Notification' in window) || Notification.permission !== 'default') return;
  try {
    if (localStorage.getItem(ASKED_KEY)) return;
  } catch {}
  try {
    localStorage.setItem(ASKED_KEY, '1');
  } catch {}
  Notification.requestPermission().catch(() => {});
}

// Screen readers hear an approval or a plan as it arrives, wherever focus is (the finished reply itself is read from
// the card's role=log). Cleared first: the same words twice in a row wouldn't be read again.
const live = document.body.appendChild(make('div', 'sr-only'));
live.setAttribute('aria-live', 'assertive');
/** Read a message out to screen readers. */
const announce = (text: string) => {
  live.textContent = '';
  setTimeout(() => (live.textContent = text), 50);
};

/** A short action-first heading; each alert surface adds the session title where it fits. */
function getHeading(session: Session, sessionStopReason: SessionStopReason, question: boolean) {
  const name = who(session.backend);
  if (sessionStopReason === SessionStopReason.Done) return `${name} finished`;
  if (sessionStopReason === SessionStopReason.Plan) return `${name} has a plan ready for review`;
  return `${name} ${question ? 'has questions' : 'needs your approval'}`;
}

type StopListener = (session: Session, reason: SessionStopReason, question: boolean) => void;
const stopListeners: StopListener[] = [];
/** `listener` runs whenever a card stops for you: its turn finished, or it waits on an approval, a question or a
 *  plan (voice mode reads the reply aloud, or says what it waits on). */
export const onStop = (listener: StopListener) => void stopListeners.push(listener);

/** Tell you a card finished or needs you, without changing focus until you choose its alert. */
export function notify(session: Session, sessionStopReason: SessionStopReason, question = false) {
  for (const listener of stopListeners) listener(session, sessionStopReason, question);
  const heading = getHeading(session, sessionStopReason, question),
    message = `${heading}: ${session.title}`,
    away = isAway();
  if (sessionStopReason !== SessionStopReason.Done) announce(message);
  if (away) {
    unread++;
    updateTitle();
  }
  if (sessionStopReason === SessionStopReason.Done) {
    if (prefs().completion === CompletionMode.None) return;
    if (!away) {
      if (!session.card.isConnected || (cur === session && watched(session.card))) return;
      const reveal = () => {
        completion.remove();
        if (!session.card.isConnected) return;
        focus(session);
        centerOn(session.card);
      };
      const show = button('Show', 'link', reveal);
      show.setAttribute('aria-label', `Show ${session.title}`);
      const close = iconButton(LUCIDE.x, 'Dismiss', () => completion.remove(), 'close');
      const completion = notice('', show, close);
      completion.classList.add('completion');
      const text = completion.firstElementChild as HTMLElement;
      text.innerHTML = LUCIDE.check;
      text.append(make('b', '', heading), make('span', 'title', session.title));
      text.onclick = reveal;
      setTimeout(() => completion.remove(), COMPLETION_NOTICE_TIMEOUT_MS);
      return;
    }
  }
  if (!away) return;
  if (!('Notification' in window) || Notification.permission !== 'granted') return;
  const notification = new Notification(heading, {
    body: session.title,
    tag: session.cid + sessionStopReason,
    silent: sessionStopReason === SessionStopReason.Done,
  });
  notification.onclick = () => {
    window.focus();
    if (session.card.isConnected) {
      focus(session);
      centerOn(session.card);
    }
    notification.close();
  };
}

/** You're back: the unread count clears. */
const markSeen = () => {
  if (unread && !isAway()) {
    unread = 0;
    updateTitle();
  }
};
addEventListener('focus', markSeen);
document.addEventListener('visibilitychange', markSeen);
