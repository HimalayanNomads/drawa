// Text files dropped or pasted into a message box (Markdown, code, JSON, logs…): read in the browser and sent to
// Claude as the file's contents, shown as a chip like any other reference. Images go through images.ts, and PDFs through pdfs.ts.
// One too big to go inside a message is kept in the card's uploads folder (/api/upload), and the message carries its path.
// ponytail: other binary files (office, archives) aren't sent; the uploads folder could carry them the same way.

import type { Ref } from '../../canvas/core/refs';
import { referable } from '../../canvas/core/refs';
import { post } from '../../lib/api';
import { base64 } from '../../lib/blobs';
import { confirmBox, make, toast } from '../../lib/dom';
import { raster } from './filetypes';
import { getPdf } from './pdfs';

// inline text goes into one message: 200KB of text is ~50k tokens, and a few of those fill a context window.
// Past that the file waits on disk for the agent to read the parts it needs; past WARN we ask first, past HARD
// (uploads.MaxFile on the server) we refuse.
const MAX = 200_000,
  TOTAL = 500_000,
  WARN = 5_000_000,
  HARD = 50_000_000;
const size = (bytes: number) =>
  bytes < 1_000_000 ? `${Math.round(bytes / 1000)}KB` : `${(bytes / 1_000_000).toFixed(1).replace(/\.0$/, '')}MB`;
const texts = new WeakMap<HTMLElement, string>();

referable('upload', {
  icon: '▤',
  label: el => el.dataset.label ?? 'file',
  content: el => {
    const storedPdf = getPdf(el);
    if (storedPdf) {
      return {
        text: '',
        document: storedPdf.data,
        documentType: 'application/pdf',
        title: storedPdf.title,
      };
    }
    const name = el.dataset.label ?? 'file';
    if (el.dataset.path) {
      return {
        text: `Attached file "${name}" (${el.dataset.size}), too big to include in this message. It is saved at \`${el.dataset.path}\`. Read the parts you need.`,
      };
    }
    const lang = /\.([\w]+)$/.exec(name)?.[1] ?? '';
    return { text: `Attached file "${name}":\n\`\`\`\`${lang}\n${texts.get(el) ?? ''}\n\`\`\`\`` };
  },
});

/** Is it text? Its type says so, or its first 4KB decode as UTF-8 with no NUL bytes (most code and config files
 *  have no type, or a wrong one). `stream`: a character cut off at the 4KB edge isn't an error. */
async function isText(f: File) {
  if (f.type.startsWith('text/') || /json|xml|yaml|javascript|typescript|markdown|sql|x-sh/.test(f.type)) return true;
  const head = new Uint8Array(await f.slice(0, 4096).arrayBuffer());
  if (head.includes(0)) return false;
  try {
    new TextDecoder('utf-8', { fatal: true }).decode(head, { stream: true });
    return true;
  } catch {
    return false;
  }
}

/** Keep a text file too big for the message in the card's uploads folder; a reference carrying its path. */
async function saved(file: File, cid: string): Promise<Ref> {
  const { path } = (await post('upload', { cid, name: file.name, data: await base64(file) })) as { path: string };
  const el = make('span');
  el.dataset.label = file.name;
  el.dataset.path = path;
  el.dataset.size = size(file.size);
  return { kind: 'upload', label: file.name, el };
}

/** Read the text files among `files` into references for the next message; say why the others were skipped. */
export async function textRefs(files: File[], cid: string): Promise<Ref[]> {
  const out: Ref[] = [],
    skipped: string[] = [];
  let total = 0;
  for (const file of files) {
    // a bitmap only reaches textRefs after failing to decode; blaming size or text would be misleading
    if (raster(file)) {
      skipped.push(`${file.name} (could not be read as an image)`);
      continue;
    }
    if (!(await isText(file))) {
      skipped.push(`${file.name} (not a text file)`);
      continue;
    }
    if (file.size <= MAX && total + file.size <= TOTAL) {
      total += file.size;
      const el = make('span');
      el.dataset.label = file.name;
      texts.set(el, await file.text());
      out.push({ kind: 'upload', label: file.name, el });
      continue;
    }
    if (file.size > HARD) {
      skipped.push(`${file.name} (over 50MB)`);
      continue;
    }
    const big = `${file.name} is ${size(file.size)}. The agent reads it from disk, and reading all of it uses a lot of its context.`;
    if (file.size > WARN && !(await confirmBox('Attach a big file?', big, 'Attach'))) continue;
    try {
      out.push(await saved(file, cid));
    } catch (e) {
      skipped.push(`${file.name} (${e instanceof Error ? e.message : 'could not be saved'})`);
    }
  }
  if (skipped.length) toast(`Not attached: ${skipped.join(', ')}. Text files, PDFs and images can be attached.`);
  return out;
}
