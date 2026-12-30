// A handoff's conversation as Markdown, kept free of the page so transcript.check.ts runs it without a browser.

const TRANSCRIPT_BYTES = 1024 * 1024; // what the host's server takes; read in pages only when needed
const OMITTED = '_Earlier turns omitted._\n\n';
const encoder = new TextEncoder();
export const handoffSize = (markdown: string) => encoder.encode(markdown).length;

/** The whole conversation as Markdown, newest turns kept when it's over the limit. */
export function transcriptOf(turns: { role: string; text: string }[], most = TRANSCRIPT_BYTES) {
  let remaining = most - handoffSize(OMITTED);
  const sections: string[] = [];
  for (const { role, text } of [...turns].reverse()) {
    const section = `${role === 'user' ? '### User' : '### Assistant'}\n\n${text.trim()}\n\n`;
    const size = handoffSize(section);
    if (size > remaining) {
      sections.push(OMITTED);
      break;
    }
    sections.push(section);
    remaining -= size;
  }
  return sections.reverse().join('').trim();
}
