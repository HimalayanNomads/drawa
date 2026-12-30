// What the Sessions list says about a session, checked without a browser. Run: cd web && pnpm dlx tsx src/panels/sessionrow.check.ts
import { SessionGroup } from '../types/windows';
import { groupFor, span } from './sessionrow';

/** Throw unless `got` equals `want`. */
const eq = (got: unknown, want: unknown, what: string) => {
  if (got !== want) throw new Error(`${what}: got ${got}, want ${want}`);
};
const SECOND = 1000,
  MINUTE = 60 * SECOND,
  HOUR = 60 * MINUTE,
  DAY = 24 * HOUR;

eq(span(0), '1s', 'never 0s');
eq(span(42 * SECOND), '42s', 'seconds');
eq(span(MINUTE - 1), '1m', 'rounds up to a minute, not 60s');
eq(span(HOUR - 1), '1h 0m', 'rounds up to an hour, not 60m');
eq(span(65 * MINUTE), '1h 5m', 'hours and minutes');
eq(span(DAY - MINUTE), '23h 59m', 'the last minute of a day');
eq(span(DAY - 1), '1d', 'rounds up to a day, not 24h 0m');
eq(span(3 * DAY + 5 * HOUR), '3d', 'days alone');

/** As much of a card as groupFor reads. */
const card = (state: string, min = false) =>
  ({ dataset: { state }, classList: { contains: (name: string) => min && name === 'min' } }) as unknown as HTMLElement;
for (const min of [false, true]) {
  eq(groupFor(card('asking', min)), SessionGroup.NeedsYou, `asking, put away: ${min}`);
  eq(groupFor(card('busy', min)), SessionGroup.Working, `busy, put away: ${min}`);
  eq(groupFor(card('done', min)), SessionGroup.Done, `done, put away: ${min}`);
  eq(groupFor(card('failed', min)), SessionGroup.Failed, `failed, put away: ${min}`);
}
eq(groupFor(card('idle')), SessionGroup.Idle, 'idle');
eq(groupFor(card('idle', true)), SessionGroup.PutAway, 'idle and put away');
eq(
  Object.values(SessionGroup).join(),
  'Needs you,Failed,Working,Done,Idle,Put away',
  'the list shows the groups in this order',
);

console.log('sessionrow: ok');
