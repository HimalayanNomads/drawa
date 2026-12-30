// The messages this browser sent. Every device with Drawa open streams the same replies, and one reads aloud only the
// replies to what was asked on it: not the computer running Drawa for a message from your phone. Kept in localStorage,
// so a browser's tabs share it (a card's own tab reads what you sent from the canvas) and no other device does.
const KEY = 'drawa:voice:sent';
const KEPT = 200; // ponytail: only the message being answered is ever looked up

const list = (): string[] => {
  try {
    return JSON.parse(localStorage.getItem(KEY) ?? '[]');
  } catch {
    return [];
  }
};

export function markSent(id: string) {
  try {
    localStorage.setItem(KEY, JSON.stringify([...list(), id].slice(-KEPT)));
  } catch {
    // storage full or blocked: replies to this message just aren't read aloud
  }
}

const OURS = /^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$/i;

/** Was the message an agent just picked up sent from this browser? `echoed`: the id the agent gave it back with.
 *  Claude and Codex return the page's own; another agent's is its own or none, so then `queued` decides: the id of the
 *  bubble this page had waiting for it. */
export function sentHere(echoed: string | undefined, queued: string | undefined) {
  const id = echoed && OURS.test(echoed) ? echoed : queued;
  return !!id && list().includes(id);
}

/** Is the turn this device's to read? A message picked up mid-turn joins the reply being written, so one from another
 *  device doesn't silence a reply this one already asked for. `before`: what the turn was so far, if it's under way. */
export const turnIsOurs = (before: boolean, here: boolean) => before || here;
