import { api, type SavedMessage } from '../../lib/api';
import type { Session } from '../../types/session';
import { hideHandover } from '../card/handoverPolicy';
import { sessionPath } from '../card/history';
import { bubbleText } from '../card/turns';

export const HANDOFF_BYTES = 16 * 1024; // the brief, which goes in the receiving agent's first message
const TRANSCRIPT_BYTES = 1024 * 1024; // the whole conversation, read in pages only when needed
const encoder = new TextEncoder();
export const handoffSize = (markdown: string) => encoder.encode(markdown).length;
export const takeoverHeading = '# Continue on the shared project';

async function savedTurns(session: Session) {
  const runs = [...(session.segments ?? [])];
  if (session.sid) runs.push({ sid: session.sid, backend: session.backend, model: session.model });
  if (!runs.length) return;
  const transcripts = await Promise.all(
    runs.map(async run => {
      const messages = await api<(SavedMessage & { uuid?: string; parent?: string; aid?: string })[]>(
        sessionPath(run.sid, run.backend),
      );
      if (!Array.isArray(messages)) throw new Error('Transcript unavailable');
      return messages.flatMap(message => {
        if (message.parent || message.aid || (message.role !== 'user' && message.role !== 'assistant')) return [];
        if (message.role === 'user' && run.retriedPromptId && message.uuid === run.retriedPromptId) return [];
        const text =
          typeof message.content === 'string'
            ? message.content
            : message.content
                .filter(block => block.type === 'text')
                .map(block => block.text ?? '')
                .join('\n\n');
        return [{ role: message.role, text: hideHandover(text) }];
      });
    }),
  );
  return transcripts.flat();
}

function visibleTurns(session: Session) {
  return [...session.log.querySelectorAll(':scope > .me, :scope > .md')].map(row => {
    const user = row.matches('.me');
    return {
      role: user ? 'user' : 'assistant',
      text: (user ? bubbleText(row) : row.textContent) ?? '',
    };
  });
}

/** What a handoff sends: a short brief the receiving agent starts from, and the whole conversation, which stays on
 *  the host (or, offline, in the guest's copy) for the agent to read only when the brief leaves something out. */
export interface HandoffParts {
  brief: string;
  transcript: string;
}

const BRIEF_MESSAGE = 1500; // characters of one user message in the brief; the transcript has the rest
const BRIEF_STOPPED = 2000; // characters of the last reply, where the work stopped
const BRIEF_BYTES = 12 * 1024;

const cut = (text: string, most: number) =>
  text.length > most ? `${text.slice(0, most).trimEnd()} … _(cut: the full text is in the conversation)_` : text;

async function conversation(session: Session) {
  const saved = await savedTurns(session).catch(() => undefined);
  const visible = visibleTurns(session);
  const turns = saved?.length ? [...saved] : visible;
  if (saved?.length && visible.length) {
    // The live card can already show a turn the provider has yet to save.
    const index = visible.findLastIndex(turn => turn.text.trim() === saved.at(-1)?.text.trim());
    if (index !== -1) turns.push(...visible.slice(index + 1));
    else if (session.pending) {
      const lastUser = visible.findLastIndex(turn => turn.role === 'user');
      if (lastUser >= 0 && !saved.some(turn => turn.text.trim() === visible[lastUser].text.trim()))
        turns.push(...visible.slice(lastUser));
    }
  }
  return turns.filter(turn => turn.text.trim() && !turn.text.startsWith(takeoverHeading));
}

/** The whole conversation as Markdown, newest turns kept when it's over the limit. */
function transcriptOf(turns: { role: string; text: string }[]) {
  let remaining = TRANSCRIPT_BYTES;
  const sections: string[] = [];
  for (const { role, text } of [...turns].reverse()) {
    const section = `${role === 'user' ? '### User' : '### Assistant'}\n\n${text.trim()}\n\n`;
    const size = handoffSize(section);
    if (size > remaining) {
      sections.push('_Earlier turns omitted._\n\n');
      break;
    }
    sections.push(section);
    remaining -= size;
  }
  return sections.reverse().join('').trim();
}

/** The brief: the task, every user message (they carry the rules), and where the work stopped. */
function briefOf(title: string, turns: { role: string; text: string }[], returning: boolean) {
  const asks = turns.filter(turn => turn.role === 'user').map(turn => turn.text.trim());
  const latest = asks.at(-1);
  const stopped = turns.findLast(turn => turn.role === 'assistant')?.text.trim();
  const head = [returning ? '# Progress on the shared project' : '# Task', title];
  if (latest) head.push('## Latest request', cut(latest, BRIEF_MESSAGE * 2));
  if (stopped) head.push('## Where it stopped', cut(stopped, BRIEF_STOPPED));
  let brief = head.join('\n\n');
  const earlier = asks.slice(0, -1);
  if (earlier.length) {
    // oldest first; when they don't all fit, the newest ones stay and the count of the rest says where they are
    const lines: string[] = [];
    let room = BRIEF_BYTES - handoffSize(brief) - 200;
    for (let i = earlier.length - 1; i >= 0; i--) {
      const line = `${i + 1}. ${cut(earlier[i], BRIEF_MESSAGE).replace(/\n+/g, ' ')}`;
      if (handoffSize(line) + 1 > room) {
        lines.push(`_${i + 1} earlier message${i ? 's are' : ' is'} in the conversation._`);
        break;
      }
      lines.push(line);
      room -= handoffSize(line) + 1;
    }
    brief += `\n\n## The user’s earlier messages\n\n${lines.reverse().join('\n')}`;
  }
  return brief;
}

export async function handoffDocument(session?: Session, returning = false): Promise<HandoffParts> {
  if (!session) return { brief: '# Task\n\nDescribe the work to continue.', transcript: '' };
  const turns = await conversation(session);
  const title = (session.title || 'Continue the current task').replace(/\s+/g, ' ').slice(0, 300);
  return { brief: briefOf(title, turns, returning), transcript: transcriptOf(turns) };
}
