// Which device reads a reply aloud. Run: cd web && pnpm dlx tsx src/lib/sent.check.ts
import { markSent, sentHere, turnIsOurs } from './sent';

const store = new Map<string, string>();
Object.assign(globalThis, {
  localStorage: { getItem: (k: string) => store.get(k) ?? null, setItem: (k: string, v: string) => store.set(k, v) },
});
const eq = (got: boolean, want: boolean, what: string) => {
  if (got !== want) throw new Error(`${what}: got ${got}, want ${want}`);
};
const mine = '11111111-1111-4111-8111-111111111111',
  theirs = '22222222-2222-4222-8222-222222222222';
markSent(mine);
eq(sentHere(mine, undefined), true, 'my message, echoed with its id');
eq(sentHere(theirs, mine), false, "another device's message, whatever this page still has queued");
eq(sentHere('msg_0e1d', mine), true, 'an agent with ids of its own: the queued bubble decides');
eq(sentHere(undefined, mine), true, 'an agent that gives no id');
eq(sentHere('msg_0e1d', undefined), false, "that agent, another device's message");
eq(turnIsOurs(true, false), true, "another device's message joining my turn");
eq(turnIsOurs(false, true), true, "my message joining another device's turn");
eq(turnIsOurs(false, false), false, "another device's turn");
console.log('sent: ok');
