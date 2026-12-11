import assert from 'node:assert/strict';
import { canUseFallback, getResetTime, hideHandover, includeHandover } from '../src/session/card/handoverPolicy.ts';

const now = 1_800_000_000;
assert.equal(getResetTime(now + 61, now), now + 61);
assert.equal(getResetTime(now - 1, now), undefined);
assert.equal(getResetTime((now + 61) * 1000, now), undefined);
assert.equal(getResetTime(undefined, now), undefined);
assert.equal(canUseFallback(undefined, now), true);
assert.equal(canUseFallback(now + 61, now), false);
assert.equal(canUseFallback(now, now), true);
assert.equal(canUseFallback(0, now), false);
assert.equal(hideHandover(includeHandover('Continue\nwith tests', 'Previous discussion')), 'Continue\nwith tests');
assert.equal(hideHandover('Ordinary message'), 'Ordinary message');
assert.equal(hideHandover(includeHandover('Keep this intact', 'Quote: [/Drawa handover context]')), 'Keep this intact');
