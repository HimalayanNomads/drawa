// Count unread events in the tab title and send system notifications while you're away. Completion alerts follow
// Settings: a toast while you're here, a system notification while away, or neither; attention alerts stay on.

import { watched } from '../../canvas/core/items';
import { seenInOwnTab } from '../../canvas/core/onlywindow';
import { onWindowsChange, reveal } from '../../canvas/core/windows';
import { who } from '../../lib/agents';
import { button, iconButton, LUCIDE, make, notice, project } from '../../lib/dom';
import { only } from '../../lib/only';
import { prefs } from '../../lib/prefs';
import { AttentionMode, CompletionMode } from '../../types/prefs';
import { type Session, SessionStopReason } from '../../types/session';
import { browserEnabledFromStorage, type NotifyKind, type PermissionState, shouldBrowserNotify } from './notifypolicy';
import { cur } from './session';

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
const BROWSER_KEY = 'drawa:notify:browser';

/** Current Notification API permission, or 'unsupported' when missing or outside a secure context. */
export function permissionState(): PermissionState {
  if (!('Notification' in window) || !window.isSecureContext) return 'unsupported';
  return Notification.permission;
}

/** Whether the per-browser notification switch is enabled (defaults to ON when unset). */
export function browserEnabled(): boolean {
  try {
    return browserEnabledFromStorage(localStorage.getItem(BROWSER_KEY));
  } catch {
    return true;
  }
}

/** Save the per-browser notification switch state. */
export function setBrowserEnabled(on: boolean): void {
  try {
    localStorage.setItem(BROWSER_KEY, on ? '1' : '0');
  } catch {}
}

/** Explicit user request (e.g. toggling the Settings switch ON) when permission is still 'default'. */
export async function requestBrowserPermission(): Promise<void> {
  if (permissionState() !== 'default') return;
  await Notification.requestPermission().catch(() => {});
}

/** Subscribe to browser permission changes, falling back to focus and visibility changes. */
export function onPermissionChange(callback: () => void): void {
  addEventListener('focus', callback);
  document.addEventListener('visibilitychange', callback);
  try {
    navigator.permissions?.query({ name: 'notifications' }).then(
      status => status.addEventListener('change', callback),
      () => {},
    );
  } catch {}
}

/** Ask for notification permission once ever, from a user action (the browser forgets a dismissed prompt). */
export function askPermission() {
  if (!browserEnabled() || permissionState() !== 'default') return;
  try {
    if (localStorage.getItem(ASKED_KEY)) return;
  } catch {}
  try {
    localStorage.setItem(ASKED_KEY, '1');
  } catch {}
  Notification.requestPermission().catch(() => {});
}

/** Post a system/browser notification if the per-browser switch, permission, and pref allow it. */
export function browserNotify(
  kind: NotifyKind,
  heading: string,
  body: string,
  tag: string,
  opts?: { silent?: boolean; whenAway?: boolean; onClick?: () => void },
): void {
  const { completion, attention } = prefs();
  if (
    !shouldBrowserNotify({
      kind,
      away: isAway(),
      whenAway: opts?.whenAway ?? true,
      switchOn: browserEnabled(),
      permission: permissionState(),
      completion,
      attention,
    })
  ) {
    return;
  }
  try {
    const notification = new Notification(heading, { body, tag, silent: opts?.silent ?? false });
    notification.onclick = () => {
      window.focus();
      opts?.onClick?.();
      notification.close();
    };
  } catch {
    // Some browsers only allow service workers to post system alerts.
  }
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
  if (sessionStopReason === SessionStopReason.Failed) return `${name} ${FAILED}`;
  if (sessionStopReason === SessionStopReason.Plan) return `${name} has a plan ready for review`;
  return `${name} ${question ? 'has questions' : 'needs your approval'}`;
}

type StopListener = (session: Session, reason: SessionStopReason, question: boolean) => void;
const stopListeners: StopListener[] = [];
/** `listener` runs whenever a card stops for you: its turn finished, or it waits on an approval, a question or a
 *  plan (voice mode reads the reply aloud, or says what it waits on). */
export const onStop = (listener: StopListener) => void stopListeners.push(listener);

/** Are you looking at this card right now? */
export const watching = (session: Session) => !isAway() && cur === session && watched(session.card);

/** "✓ Claude finished  title   Show ×", in the corner stack: Show goes to `session`. */
function cardNotice(
  session: Session,
  icon: string,
  heading: string,
  title: string,
  dismiss: () => void,
  shown = dismiss,
) {
  const showCard = () => {
    shown();
    if (session.card.isConnected) reveal(session.card);
  };
  const show = button('Show', 'link', showCard);
  show.setAttribute('aria-label', `Show ${session.title}`);
  const card = notice('', show, iconButton(LUCIDE.x, 'Dismiss', dismiss, 'close'));
  card.classList.add('completion');
  const text = card.firstElementChild as HTMLElement;
  text.innerHTML = icon;
  text.append(make('b', '', heading), make('span', 'title', title));
  text.onclick = showCard;
  return card;
}

/** What one message says for all of `sessions`: "3 sessions need you" (`one` when it's alone), and their titles. */
const together = (sessions: Session[], one: string, many: string): [heading: string, titles: string] => [
  sessions.length > 1 ? `${sessions.length} sessions ${many}` : one,
  sessions.map(session => session.title).join(', '),
];

// sessions that need you and that you haven't gone to or dismissed, each with its heading. One message for them all:
// it stays up, so one each would pile up over the canvas.
const waiting = new Map<Session, string>();
const DIAMOND = '<svg viewBox="0 0 16 16"><path d="M8 1.5 14.5 8 8 14.5 1.5 8Z"/></svg>'; // as in the Sessions list
let waitingNotice: HTMLElement | undefined,
  waitingShown = '';
function showWaiting() {
  for (const session of waiting.keys())
    if (!session.asks.size || !session.card.isConnected || watching(session)) waiting.delete(session);
  const sessions = [...waiting.keys()],
    [first] = sessions,
    [heading, titles] = together(sessions, waiting.get(first) ?? '', 'need you');
  if (waitingShown === heading + titles) return; // redrawing would drop focus from its buttons
  waitingShown = heading + titles;
  waitingNotice?.remove();
  waitingNotice = undefined;
  if (!first) return;
  const dismiss = () => {
    waiting.clear();
    showWaiting();
  };
  waitingNotice = cardNotice(first, DIAMOND, heading, titles, dismiss, () => lookedAt(first));
  waitingNotice.classList.add('waiting');
  waitingNotice.removeAttribute('role'); // announce() has said it
}
onWindowsChange(showWaiting); // answered, or closed

// sessions whose turn just failed. One message for those that fail together: a server restart cuts off every session
// that was working. It goes three seconds after the last of them.
const failures = new Set<Session>();
const FAILED = 'hit an error';
let failuresNotice: HTMLElement | undefined, failuresTimer: ReturnType<typeof setTimeout> | undefined;
function showFailures() {
  clearTimeout(failuresTimer);
  failuresNotice?.remove();
  const [first] = failures;
  if (!first) return;
  const dismiss = () => {
    failures.clear();
    showFailures();
  };
  failuresTimer = setTimeout(dismiss, COMPLETION_NOTICE_TIMEOUT_MS);
  if (isAway()) return; // notify() sends a system notification instead
  const [heading, titles] = together([...failures], `${who(first.backend)} ${FAILED}`, FAILED);
  failuresNotice = cardNotice(first, LUCIDE.circleX, heading, titles, dismiss, () => lookedAt(first));
  failuresNotice.classList.add('failed');
}

/** You went to this card: its message has done its job. */
export function lookedAt(session: Session) {
  if (waiting.delete(session)) showWaiting();
  if (failures.delete(session)) showFailures();
}

/** Tell you a card finished or needs you, without changing focus until you choose its alert. */
export function notify(session: Session, sessionStopReason: SessionStopReason, question = false) {
  for (const listener of stopListeners) listener(session, sessionStopReason, question);
  if (only || seenInOwnTab(session.cid)) return; // the canvas tab tells you, unless you're at the session's own tab
  const heading = getHeading(session, sessionStopReason, question),
    message = `${heading}: ${session.title}`,
    failed = sessionStopReason === SessionStopReason.Failed,
    over = failed || sessionStopReason === SessionStopReason.Done, // else it waits for you
    away = isAway();
  if (!over) announce(message);
  if (away) {
    unread++;
    updateTitle();
  }
  if (over) {
    if (prefs().completion === CompletionMode.None) return;
    if (!away && (!session.card.isConnected || watching(session))) return;
    if (failed) {
      failures.add(session);
      showFailures();
    } else if (!away) {
      const completion = cardNotice(session, LUCIDE.check, heading, session.title, () => completion.remove());
      setTimeout(() => completion.remove(), COMPLETION_NOTICE_TIMEOUT_MS);
      return;
    }
  } else if (prefs().attention !== AttentionMode.None) {
    waiting.set(session, heading);
    showWaiting();
  }
  if (!away) return;
  const kind: NotifyKind = over ? 'finished' : 'attention',
    about = failed ? [...failures] : [session],
    [{ card, cid }] = about; // (the same tag replaces the notification sent for fewer of them)
  browserNotify(kind, ...together(about, heading, FAILED), cid + sessionStopReason, {
    silent: over,
    onClick: () => {
      if (card.isConnected) reveal(card);
    },
  });
}

/** You're back: the unread count clears. */
const markSeen = () => {
  if (unread && !isAway()) {
    unread = 0;
    updateTitle();
  }
  showWaiting(); // you may have come back to the very card
};
addEventListener('focus', markSeen);
document.addEventListener('visibilitychange', markSeen);
