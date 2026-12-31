// A handoff's conversation as Markdown, kept free of the page so transcript.check.ts runs it without a browser.

const TRANSCRIPT_BYTES = 1024 * 1024; // what the host's server takes; read in pages only when needed
const OMITTED = '_Earlier turns omitted._\n\n';
const encoder = new TextEncoder();
export const handoffSize = (markdown: string) => encoder.encode(markdown).length;

const CUT = '\n\n_(the middle of this turn is left out)_\n\n';
const decoder = new TextDecoder();

/** The start and end of a section too big for `room` bytes. */
function cutTo(section: string, room: number) {
  const bytes = encoder.encode(section);
  const half = Math.floor((room - handoffSize(CUT)) / 2) - 6; // (half a character at a cut decodes to a longer mark)
  return `${decoder.decode(bytes.slice(0, half))}${CUT}${decoder.decode(bytes.slice(-half)).trim()}\n\n`;
}

/** The whole conversation as Markdown, newest turns kept when it's over the limit. */
export function transcriptOf(turns: { role: string; text: string }[], most = TRANSCRIPT_BYTES) {
  let remaining = most - handoffSize(OMITTED);
  const sections: string[] = [];
  for (const { role, text } of [...turns].reverse()) {
    const section = `${role === 'user' ? '### User' : '### Assistant'}\n\n${text.trim()}\n\n`;
    const size = handoffSize(section);
    if (size > remaining) {
      if (remaining > 200) sections.push(cutTo(section, remaining)); // a pasted log mustn't drop the whole conversation
      sections.push(OMITTED);
      break;
    }
    sections.push(section);
    remaining -= size;
  }
  return sections.reverse().join('').trim();
}
