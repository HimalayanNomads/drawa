// Turning an agent's Markdown into what's worth saying aloud, as it streams (session/composer/readaloud.ts). No
// imports: speakable.check.ts runs it without a browser.

/** Markdown as it streams, turned into words worth hearing: code blocks and tables named once, links read by their
 *  text, bare addresses as "a link", list items and headings each their own sentence. Only finished lines get the
 *  full treatment, so text already turned into speech stays the same as more streams in; `final` finishes the last
 *  line too. */
export function speakable(markdown: string, final: boolean): string {
  const lines = markdown.split('\n'),
    partial = final ? '' : (lines.pop() ?? '');
  let out = '',
    fence = false,
    table = false;
  const inline = (line: string) =>
    line
      .replace(/!\[[^\]]*\]\([^)]*\)/g, '') // pictures
      .replace(/\[([^\]]*)\]\([^)]*\)/g, '$1') // links: their text
      .replace(/https?:\/\/\S+/g, 'a link')
      .replace(/^\s{0,3}(#{1,6}\s+|>\s?|[-*+]\s+|\d+[.)]\s+)/, '') // heading, quote, list marks
      .replace(/[*`~]/g, '')
      .replace(/\s+/g, ' ')
      .trim();
  for (const line of lines) {
    if (/^\s*(```|~~~)/.test(line)) {
      if (!fence) out += 'The code is on screen. ';
      fence = !fence;
      continue;
    }
    if (fence) continue;
    if (/^\s*\|/.test(line)) {
      if (!table) out += 'There is a table on screen. ';
      table = true;
      continue;
    }
    table = false;
    const words = inline(line);
    if (words) out += /[.!?:;]$/.test(words) ? `${words} ` : `${words}. `;
  }
  if (!fence && partial && !/^\s*(```|~~~|\|)/.test(partial)) out += inline(partial);
  return out;
}

/** Where the last finished sentence in `text` ends, at or after `from` (0 if none): a sentence counts as finished
 *  once something follows its full stop, so "3.5" and "e.g." mid-stream aren't cut. */
export function lastSentenceEnd(text: string, from: number) {
  let end = 0;
  for (const match of text.slice(from).matchAll(/[.!?:;]+(?=\s)/g)) end = from + match.index + match[0].length;
  return end;
}

/** Text cut into the pieces a voice reads one at a time: after a sentence's punctuation where a space follows, and at
 *  line breaks. "main.go", "3.5", ".env" and "10:30" stay whole. */
export const sentences = (text: string) =>
  text
    .split(/(?<=[.!?;:])\s+|\n+/)
    .map(piece => piece.trim())
    .filter(Boolean);
