// How Claude model ids and aliases read. Run: cd web && pnpm dlx tsx src/session/card/modelname.check.ts
import { claudeName } from './modelname';

/** Throw unless `got` equals `want`. */
const eq = (got: unknown, want: unknown, what: string) => {
  if (got !== want) throw new Error(`${what}: got ${got}, want ${want}`);
};

const models = [
  { value: 'default', displayName: 'Default (recommended)', description: 'Opus 5.5 · Most capable for complex work' },
  { value: 'opus', displayName: 'Opus', description: 'Opus 5.5 · Most capable for complex work' },
  { value: 'sonnet[1m]', displayName: 'Sonnet (1M context)', description: 'Sonnet 5.5 for long sessions' },
  { value: 'haiku', displayName: 'Haiku', description: 'Haiku 5.5 · Fastest for quick answers' },
];

eq(claudeName('claude-opus-5-5'), 'Opus 5.5', 'an id formats from its pattern');
eq(claudeName('claude-fable-5-2'), 'Fable 5.2', 'a new family formats too');
eq(claudeName('claude-sonnet-5-5-20261101'), 'Sonnet 5.5', 'a dated id drops the date');
eq(claudeName('claude-opus-5-5[1m]'), 'Opus 5.5 1M', 'a 1M id gets the suffix');
eq(claudeName('claude-opus-6'), 'Opus 6', 'an id without a minor version');
eq(claudeName('claude-3-5-sonnet-20241022'), 'Sonnet 3.5', 'an old version-first id');
eq(claudeName('default', models), 'Default model', 'default');
eq(claudeName('', models), 'Default model', 'no model');
eq(claudeName('opus', models), 'Opus 5.5', 'an alias takes its version from the model list');
eq(claudeName('opus[1m]', models), 'Opus 5.5 1M', 'a 1M alias falls back to the plain alias entry');
eq(claudeName('sonnet[1m]', models), 'Sonnet 5.5 1M', 'a 1M alias listed itself');
eq(claudeName('haiku', models), 'Haiku 5.5', 'haiku');
eq(claudeName('fable'), 'Fable', 'an alias the list lacks is just its family');
console.log('modelname: all checks pass');
