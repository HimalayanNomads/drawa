// Browser notification decision rules. Run: cd web && pnpm dlx tsx src/session/card/notify.check.ts
import { AttentionMode, CompletionMode } from '../../types/prefs';
import {
  type BrowserNotifyDecision,
  browserEnabledFromStorage,
  type PermissionState,
  shouldBrowserNotify,
} from './notifypolicy';

/** Throw unless `got` equals `want`. */
const eq = (got: unknown, want: unknown, what: string) => {
  if (got !== want) throw new Error(`${what}: got ${got}, want ${want}`);
};

const base = (overrides: Partial<BrowserNotifyDecision> = {}): BrowserNotifyDecision => ({
  kind: 'finished',
  away: true,
  whenAway: true,
  switchOn: true,
  permission: 'granted',
  completion: CompletionMode.Toast,
  attention: AttentionMode.Alert,
  ...overrides,
});

// Storage key defaults: absent or '1' => ON, '0' => OFF.
eq(browserEnabledFromStorage(null), true, 'absent browser switch key defaults to ON');
eq(browserEnabledFromStorage('1'), true, 'explicit 1 is ON');
eq(browserEnabledFromStorage('0'), false, 'explicit 0 is OFF');

// Regression: switch key absent + granted => behaves like today.
eq(
  shouldBrowserNotify(base({ switchOn: browserEnabledFromStorage(null) })),
  true,
  'regression: absent switch + granted + away + toast fires for finished',
);
eq(
  shouldBrowserNotify(base({ kind: 'attention', switchOn: browserEnabledFromStorage(null) })),
  true,
  'regression: absent switch + granted + away + alert fires for attention',
);

// Permission states.
for (const permission of ['default', 'denied', 'unsupported'] as PermissionState[]) {
  eq(shouldBrowserNotify(base({ permission })), false, `finished blocked when permission=${permission}`);
  eq(
    shouldBrowserNotify(base({ kind: 'attention', permission })),
    false,
    `attention blocked when permission=${permission}`,
  );
}

// Switch ON vs OFF.
eq(shouldBrowserNotify(base({ switchOn: false })), false, 'switch OFF suppresses finished');
eq(shouldBrowserNotify(base({ kind: 'attention', switchOn: false })), false, 'switch OFF suppresses attention');

// Away vs on-page, and whenAway false (remote runs).
eq(shouldBrowserNotify(base({ away: false, whenAway: true })), false, 'finished does not fire when on page');
eq(
  shouldBrowserNotify(base({ kind: 'attention', away: false, whenAway: true })),
  false,
  'attention does not fire when on page',
);
eq(
  shouldBrowserNotify(base({ away: false, whenAway: false })),
  true,
  'remote run (whenAway=false) fires even when on page',
);
eq(
  shouldBrowserNotify(base({ away: false, whenAway: false, switchOn: false })),
  false,
  'remote run respects switch OFF',
);
eq(
  shouldBrowserNotify(base({ away: false, whenAway: false, completion: CompletionMode.None })),
  false,
  'remote run respects completion=none',
);
eq(
  shouldBrowserNotify(base({ away: false, whenAway: false, permission: 'denied' })),
  false,
  'remote run respects denied permission',
);

// Pref independence: completion governs finished; attention governs needs-you.
eq(
  shouldBrowserNotify(base({ kind: 'finished', completion: CompletionMode.None })),
  false,
  'completion=none suppresses finished',
);
eq(
  shouldBrowserNotify(base({ kind: 'attention', completion: CompletionMode.None })),
  true,
  'completion=none does not suppress attention',
);
eq(
  shouldBrowserNotify(base({ kind: 'attention', attention: AttentionMode.None })),
  false,
  'attention=none suppresses attention',
);
eq(
  shouldBrowserNotify(base({ kind: 'finished', attention: AttentionMode.None })),
  true,
  'attention=none does not suppress finished',
);

console.log('notify: ok');
