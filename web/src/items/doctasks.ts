// A scratchpad's to-do boxes, ticked from its rendered view: which source line each box is. Checked by doctasks.check.ts.
const TASK = /^(\s*(?:>\s*)*(?:[-*+]|\d+[.)])\s+\[)[ xX](\])(?=\s+\S)/; // with no text after it, marked draws no box: not counted
/** The source with its `index`th task item (counted in order, code blocks skipped) ticked or not. */
export function tickTask(src: string, index: number, done: boolean) {
  let fence = '', // the open code fence's marker run, '' outside one
    seen = 0;
  const lines = src.split('\n');
  for (const [at, line] of lines.entries()) {
    const mark = /^\s*(`{3,}|~{3,})(.*)$/.exec(line);
    // A fence closes only on a bare run of its own char at least as long as the opener (CommonMark).
    if (mark && !fence) fence = mark[1];
    else if (mark && mark[1][0] === fence[0] && mark[1].length >= fence.length && !mark[2].trim()) {
      fence = '';
      continue;
    }
    if (fence || !TASK.test(line) || seen++ !== index) continue;
    lines[at] = line.replace(TASK, `$1${done ? 'x' : ' '}$2`);
    break;
  }
  return lines.join('\n');
}
