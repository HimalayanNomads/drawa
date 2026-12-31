// Run: cd web && pnpm dlx tsx src/session/share/slots.check.ts
import { relaySlots } from './slots';

const slotFor = relaySlots(3);
const ends: (() => void)[] = [];
const started: string[] = [];
const run = (tool: string) =>
  void slotFor(tool)(() => {
    started.push(tool);
    return new Promise<void>(end => ends.push(end));
  });
const settle = () => new Promise(done => setTimeout(done, 5));
const expect = (want: string) => {
  if (started.join() !== want) throw new Error(`started ${started.join()}, not ${want}`);
};

// long commands never hold every slot: a file can still be read
for (let i = 0; i < 4; i++) run('run_named_command');
run('read_file');
await settle();
expect('run_named_command,run_named_command,read_file');
run('grep'); // all three are busy now
await settle();
expect('run_named_command,run_named_command,read_file');
ends[2]();
await settle();
expect('run_named_command,run_named_command,read_file,grep');
ends[0](); // a command's end lets the next command in
await settle();
expect('run_named_command,run_named_command,read_file,grep,run_named_command');
console.log('slots: ok');
