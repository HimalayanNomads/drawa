// Count unread events in the tab title and send system notifications while you're away. Completion alerts follow
// Settings: a toast while you're here, a system notification while away, or neither; attention alerts stay on.

import { watched } from '../../canvas/core/items';
import { centerOn } from '../../canvas/core/placement';
import { who } from '../../lib/agents';
import { button, iconButton, LUCIDE, make, notice, project } from '../../lib/dom';
import { prefs } from '../../lib/prefs';
import { CompletionMode } from '../../types/prefs';
import { type Session, SessionStopReason } from '../../types/session';
import { browserEnabledFromStorage, type NotifyKind, type PermissionState, shouldBrowserNotify } from './notifypolicy';
import { cur, focus } from './session';

export { type NotifyKind, type PermissionState, shouldBrowserNotify };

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
  try {
    await new Promise<void>(resolve => {
      const result = Notification.requestPermission(() => resolve());
      if (result && typeof result.then === 'function')
        result.then(
          () => resolve(),
          () => resolve(),
        );
    });
  } catch {}
}

/** Subscribe to browser permission changes, falling back to focus and visibility changes. */
export function onPermissionChange(cb: () => void): () => void {
  let disposed = false;
  let status: PermissionStatus | undefined;
  const refresh = () => {
    if (!disposed) cb();
  };
  addEventListener('focus', refresh);
  document.addEventListener('visibilitychange', refresh);
  try {
    navigator.permissions?.query({ name: 'notifications' }).then(
      s => {
        if (disposed) return;
        status = s;
        status.addEventListener('change', refresh);
      },
      () => {},
    );
  } catch {}
  return () => {
    disposed = true;
    removeEventListener('focus', refresh);
    document.removeEventListener('visibilitychange', refresh);
    status?.removeEventListener('change', refresh);
  };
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
  if (sessionStopReason === SessionStopReason.Plan) return `${name} has a plan ready for review`;
  return `${name} ${question ? 'has questions' : 'needs your approval'}`;
}

/** Tell you a card finished or needs you, without changing focus until you choose its alert. */
export function notify(session: Session, sessionStopReason: SessionStopReason, question = false) {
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
  const kind: NotifyKind = sessionStopReason === SessionStopReason.Done ? 'finished' : 'attention';
  browserNotify(kind, heading, session.title, session.cid + sessionStopReason, {
    silent: sessionStopReason === SessionStopReason.Done,
    onClick: () => {
      if (session.card.isConnected) {
        focus(session);
        centerOn(session.card);
      }
    },
  });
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
