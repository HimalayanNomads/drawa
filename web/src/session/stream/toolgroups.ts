// Consecutive calls to the same tool fold into one row ("WebSearch ×4") that opens to show each call. The calls stay
// direct children of the log (content-visibility, and everything that reads rows finds them as before): the group is
// a row of its own just before them, and folding hides them by class.
import { make } from '../../lib/dom';

const groupOf = new WeakMap<HTMLElement, HTMLDetailsElement>();
const membersOf = new WeakMap<HTMLDetailsElement, HTMLElement[]>();

/** A group row for a run of calls, folding them while it's closed. */
function groupRow(label: string) {
  const group = make('details', 'toolgroup'),
    summary = make('summary');
  // the failed count has its own span: .st is the spinner while another call in the run still works
  summary.append(make('b', '', label), make('span', 'arg'), make('span', 'nfail'), make('span', 'st'));
  group.append(summary);
  group.addEventListener('toggle', () =>
    membersOf.get(group)?.forEach(member => member.classList.toggle('folded', !group.open)),
  );
  return group;
}

/** A tool call's row, just appended to the log: it joins the row before it when that's a call to the same tool. */
export function joinRun(row: HTMLElement, name: string, label: string) {
  row.dataset.tool = name;
  const previous = row.previousElementSibling;
  if (!(previous instanceof HTMLElement) || previous.dataset.tool !== name) return;
  let group = groupOf.get(previous);
  if (!group) {
    group = groupRow(label);
    previous.before(group);
    membersOf.set(group, [previous]);
    groupOf.set(previous, group);
    previous.classList.add('in-group', 'folded');
    group.querySelector('.arg')!.textContent = previous.querySelector('summary .arg')?.textContent ?? '';
  }
  const members = membersOf.get(group)!;
  members.push(row);
  groupOf.set(row, group);
  row.classList.add('in-group');
  row.classList.toggle('folded', !group.open);
  group.querySelector('b')!.textContent = `${label} ×${members.length}`;
  settleGroup(row);
}

/** A call's argument is known: its group's row shows the newest one. */
export function groupArg(row: HTMLElement, arg: string) {
  const group = groupOf.get(row);
  if (group) group.querySelector('.arg')!.textContent = arg;
}

/** A call in a group changed state: the group runs while any of its calls does, and says when one failed. */
export function settleGroup(row: HTMLElement) {
  const group = groupOf.get(row);
  if (!group) return;
  const members = membersOf.get(group)!,
    failed = members.filter(member => member.classList.contains('bad')).length;
  group.classList.toggle(
    'run',
    members.some(member => member.classList.contains('run')),
  );
  group.classList.toggle('bad', failed > 0);
  group.querySelector('.nfail')!.textContent = failed ? `${failed} failed` : '';
}
