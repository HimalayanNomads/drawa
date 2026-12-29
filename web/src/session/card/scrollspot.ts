// Where you were reading in a card's log, kept across a reload or a workspace switch. A row and the pixels into it,
// not a scroll distance: off-screen rows only have estimated heights (content-visibility), so distances don't hold.
import type { Session } from '../../types/session';

export interface ScrollSpot {
  row: number; // counted from the end, which is where a log grows
  into: number;
}

const topOf = (log: HTMLElement, row: HTMLElement) => row.offsetTop - (log.firstElementChild as HTMLElement).offsetTop;

/** The row at the top of the log now; nothing while it follows the end. Reads layout, so only call it on the way out. */
export function spotOf(S: Session): ScrollSpot | undefined {
  if (S.atEnd) return;
  const rows = S.log.children as HTMLCollectionOf<HTMLElement>,
    at = S.log.scrollTop;
  let low = 0,
    high = rows.length - 1;
  while (low < high) {
    const mid = Math.ceil((low + high) / 2);
    if (topOf(S.log, rows[mid]) <= at) low = mid;
    else high = mid - 1;
  }
  if (rows[low]) return { row: rows.length - low, into: Math.round(at - topOf(S.log, rows[low])) };
}

/** Scroll back to a saved spot. Over a few frames: rows take their real height only once they're on screen. */
export function goToSpot(S: Session, spot: ScrollSpot, frames = 4) {
  const row = S.log.children[S.log.children.length - spot.row] as HTMLElement | undefined;
  if (!row) return;
  S.unpin?.();
  S.atEnd = false;
  S.log.scrollTop = topOf(S.log, row) + spot.into;
  if (frames > 1) requestAnimationFrame(() => goToSpot(S, spot, frames - 1));
}
