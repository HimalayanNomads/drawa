// What the Sessions list (windowspane.ts) says about a session: its group and mark, where it left off, and since when.
import { SessionGroup } from '../types/windows';

/** Put away: a card folded to its chip. */
export const folded = (card: HTMLElement) => card.classList.contains('min');
/** A folded card that works, needs you or just finished stays with those: that matters more. */
export function groupFor(card: HTMLElement): SessionGroup {
  if (card.dataset.state === 'asking') return SessionGroup.NeedsYou;
  if (card.dataset.state === 'failed') return SessionGroup.Failed;
  if (card.dataset.state === 'busy') return SessionGroup.Working;
  if (card.dataset.state === 'done') return SessionGroup.Done; // finished since you put it away, too
  return folded(card) ? SessionGroup.PutAway : SessionGroup.Idle;
}
/** Each one's mark: a shape of its own, so it doesn't take color to tell them apart. */
export const MARKS: Record<SessionGroup, string> = {
  [SessionGroup.NeedsYou]: '<path d="M8 1.5 14.5 8 8 14.5 1.5 8Z"/>',
  [SessionGroup.Failed]: '<path d="M4 4l8 8M12 4l-8 8"/>',
  [SessionGroup.Working]: '<circle cx="8" cy="8" r="5.5"/><path d="M8 2.5A5.5 5.5 0 0 1 13.5 8"/>',
  [SessionGroup.Done]: '<path d="M3 8.5 6.5 12 13 4.5"/>',
  [SessionGroup.Idle]: '<circle cx="8" cy="8" r="3"/>',
  [SessionGroup.PutAway]: '<path d="M4 8h8"/>',
};
/** What it waits for you to answer: the command or file, or its question. */
const waitingFor = (card: HTMLElement) =>
  [...card.querySelectorAll('.ask:not(.done)')].pop()?.querySelector('legend, code')?.textContent?.trim() ?? '';

/** Where it left off: what it waits for, else the start of its last reply, step or error. */
export function leftOff(card: HTMLElement) {
  if (card.dataset.state === 'asking') return waitingFor(card);
  // back from the end, not over a copy of every row: the list asks each second for each working session
  let last = card.querySelector('.log[data-ink^="c:"]')?.lastElementChild;
  while (last && !(last.matches('.md, .err, details.tool') && last.textContent?.trim()))
    last = last.previousElementSibling;
  const said = last?.matches('.md') ? last.firstElementChild : last?.querySelector('summary');
  // a tool's summary is its name, argument and state side by side, with no space of their own
  const text = said?.matches('summary')
    ? [...said.children].map(c => c.textContent).join(' ')
    : (said ?? last)?.textContent;
  return (text ?? '').replace(/\s+/g, ' ').trim().slice(0, 160);
}
/** How long it has been so (its group says what); empty when that isn't known. */
export const age = (card: HTMLElement) => (card.dataset.at ? span(Date.now() - Number(card.dataset.at)) : '');

/** "42s", "3m", "1h 5m", "3d". */
export const span = (ms: number) => {
  const seconds = Math.max(1, Math.round(ms / 1000));
  if (seconds < 60) return `${seconds}s`;
  const minutes = Math.round(seconds / 60);
  if (minutes < 60) return `${minutes}m`;
  return minutes < 1440 ? `${Math.floor(minutes / 60)}h ${minutes % 60}m` : `${Math.floor(minutes / 1440)}d`;
};
