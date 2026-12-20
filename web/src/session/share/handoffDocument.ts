import { api, type SavedMessage } from '../../lib/api';
import type { Session } from '../../types/session';
import { hideHandover } from '../card/handoverPolicy';
import { sessionPath } from '../card/history';
import { bubbleText } from '../card/turns';

export const HANDOFF_BYTES = 96 * 1024;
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

export async function handoffDocument(session?: Session, returning = false) {
  if (!session) return '# Task\n\nDescribe the work to continue.';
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
  const header = returning ? '# Progress on the shared project' : '# Task';
  const title = (session.title || 'Continue the current task').replace(/\s+/g, ' ').slice(0, 300);
  const intro = `${header}\n\n${title}\n\n## Conversation\n\n`;
  const omitted = '_Earlier turns omitted to fit this handoff._\n\n';
  let remaining = HANDOFF_BYTES - handoffSize(intro + omitted) - 1;
  const sections = [];
  let trimmed = false;
  for (const { role, text } of turns.reverse()) {
    if (!text.trim() || (returning && text.startsWith(takeoverHeading))) continue;
    const heading = role === 'user' ? '### User' : '### Assistant';
    const section = `${heading}\n\n${text.trim()}\n\n`;
    const size = handoffSize(section);
    if (size > remaining) {
      trimmed = true;
      if (!sections.length) {
        const bytes = encoder.encode(text);
        const last = new TextDecoder('utf-8', { ignoreBOM: true }).decode(bytes.slice(-Math.max(1, remaining - 64)));
        sections.push(`${heading}\n\n_Earlier text omitted._\n\n${last}`);
      }
      break;
    }
    sections.push(section);
    remaining -= size;
  }
  return (
    intro +
    (trimmed ? omitted : '') +
    (sections.reverse().join('') || '_No conversation is available yet._')
  ).trim();
}
