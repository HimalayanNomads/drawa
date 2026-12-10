// Ticking a scratchpad's to-dos. Run: cd web && pnpm dlx tsx src/items/doctasks.check.ts
import { tickTask } from './doctasks';

const eq = (got: string, want: string, what: string) => {
  if (got !== want) throw new Error(`${what}: got ${JSON.stringify(got)}, want ${JSON.stringify(want)}`);
};
const src = '# Plan\n\n- [ ] one\n```\n- [ ] in code\n```\n* [x] two\n1. [ ] three\n> - [ ] quoted';
eq(tickTask(src, 0, true), src.replace('- [ ] one', '- [x] one'), 'first');
eq(tickTask(src, 1, false), src.replace('* [x] two', '* [ ] two'), 'skips the code block');
eq(tickTask(src, 2, true), src.replace('1. [ ] three', '1. [x] three'), 'numbered');
eq(tickTask(src, 3, true), src.replace('> - [ ] quoted', '> - [x] quoted'), 'quoted');
eq(tickTask(src, 9, true), src, 'out of range: unchanged');
eq(tickTask('- [ ] \n- [ ] real', 0, true), '- [ ] \n- [x] real', 'an empty item draws no box');
eq(
  tickTask('~~~\n```\n- [ ] in code\n~~~\n- [ ] real', 0, true),
  '~~~\n```\n- [ ] in code\n~~~\n- [x] real',
  'backticks inside a tilde fence',
);
eq(
  tickTask('````\n```\n- [ ] in code\n````\n- [ ] real', 0, true),
  '````\n```\n- [ ] in code\n````\n- [x] real',
  'a shorter run does not close',
);
eq(
  tickTask('```\n```js\n- [ ] in code\n```\n- [ ] real', 0, true),
  '```\n```js\n- [ ] in code\n```\n- [x] real',
  'an info string does not close',
);
console.log('doctasks ok');
