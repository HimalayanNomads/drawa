// A scratchpad's to-do boxes, ticked from its rendered view: which source line each box is. Checked by doctasks.check.ts.
const TASK = /^(\s*(?:>\s*)*(?:[-*+]|\d+[.)])\s+\[)[ xX](\])(?=\s+\S)/; // with no text after it, marked draws no box: not counted
/** The source with its `index`th task item (counted in order, code blocks skipped) ticked or not. */
export function tickTask(src: string, index: number, done: boolean) {
  let fenced = false,
    seen = 0;
  const lines = src.split('\n');
  for (const [at, line] of lines.entries()) {
    if (/^\s*(```|~~~)/.test(line)) fenced = !fenced;
    if (fenced || !TASK.test(line) || seen++ !== index) continue;
    lines[at] = line.replace(TASK, `$1${done ? 'x' : ' '}$2`);
    break;
  }
  return lines.join('\n');
}
