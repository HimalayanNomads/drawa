// Run: cd web && pnpm dlx tsx src/session/share/transcript.check.ts
import { handoffSize, transcriptOf } from './transcript';

const turns = Array.from({ length: 40 }, (_, i) => ({
  role: i % 2 ? 'assistant' : 'user',
  text: `turn ${i} ${'x'.repeat(i)}`,
}));
const all = transcriptOf(turns);
if (!all.includes('turn 0\n') || all.includes('omitted')) throw new Error('a short conversation goes whole');
// whatever room the last kept turn leaves, the note about the rest fits in the limit too
for (let most = 200; most < 900; most++) {
  const cut = transcriptOf(turns, most);
  if (handoffSize(cut) > most) throw new Error(`${handoffSize(cut)} bytes for a limit of ${most}`);
  if (!cut.startsWith('_Earlier turns omitted._') || !cut.includes('turn 39 '))
    throw new Error(`cut wrongly at ${most}`);
}
// one turn over the limit is cut, not dropped with everything before it
for (const mark of ['x', 'é', '👩‍💻'])
  for (let most = 1000; most < 1040; most++) {
    const log = transcriptOf([...turns, { role: 'user', text: `Fix this: ${mark.repeat(5000)} the end` }], most);
    if (handoffSize(log) > most) throw new Error(`${handoffSize(log)} bytes for a limit of ${most}`);
    if (!log.includes('Fix this') || !log.endsWith('the end')) throw new Error('a big last turn is lost');
  }
console.log('transcript: ok');
