// Two sessions changing one file. Every session works in the same project folder, so one session's edits can land
// on top of another's without either agent knowing. When a session edits or writes a file that another open card
// changed too, both Files windows mark the file's row and a toast names the two sessions (once per file and pair).
import { toast } from '../../lib/dom';
import type { Session } from '../../types/session';

/** The open sessions that changed each file (by path), as their cards saw it on this page. */
const changers = new Map<string, Set<Session>>();
/** File and pair already warned about: "path\ncid\ncid", the two card ids sorted. */
const warned = new Set<string>();

/** Session `S` edited or wrote `path` (the tool call succeeded): returns the other open sessions that changed it too
 *  (none: no clash). `live`: it happened just now, not in a transcript replayed on restore or reload or a backlog read
 *  on (re)attach, so a toast is worth showing; those are noted silently, so the tags come back after a reload.
 *  ponytail: any earlier change by a card that's still open counts, however long ago; a time window (or the file's
 *  git status) could tell a real overlap from two edits an hour apart */
export function noteChange(S: Session, path: string, live: boolean): Session[] {
  let sessions = changers.get(path);
  if (!sessions) changers.set(path, (sessions = new Set()));
  sessions.add(S);
  const others = [...sessions].filter(other => other !== S);
  if (live)
    for (const other of others) {
      const key = [path, ...[S.cid, other.cid].sort()].join('\n');
      if (warned.has(key)) continue;
      warned.add(key);
      toast(
        `Two sessions changed ${path}: “${S.title}” and “${other.title}”. They share the project folder, so one may undo the other’s edits.`,
      );
    }
  return others;
}

/** A card closed: its changes no longer clash with anyone's. Returns the files whose clash it was part of. */
export function forgetChanges(S: Session): string[] {
  const touched: string[] = [];
  for (const [path, sessions] of changers) {
    if (!sessions.delete(S)) continue;
    if (sessions.size) touched.push(path);
    else changers.delete(path);
  }
  for (const key of warned) if (key.split('\n').includes(S.cid)) warned.delete(key);
  return touched;
}

/** The open sessions that changed `path`. */
export const changersOf = (path: string) => [...(changers.get(path) ?? [])];
