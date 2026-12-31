// JSON endpoints served by the Go server.
import { takeOver } from './tabs';

export interface TreeItem {
  name: string;
  dir: boolean;
  more?: number;
} // more: a folder's last row, standing for N entries not sent
export interface SessionInfo {
  id: string;
  title: string;
  mtime: number;
  backend?: string;
}
export interface SavedMessage {
  role: 'user' | 'assistant';
  content: string | ContentBlock[];
  error?: boolean; // not a reply: the error its turn ended on
}
export interface ContentBlock {
  type: string;
  id?: string;
  name?: string;
  text?: string;
  thinking?: string;
  input?: unknown;
  tool_use_id?: string;
  content?: string | { text?: string }[];
  is_error?: boolean;
}

/** The JSON answer; a failed request throws an Error with the status in its message, and the answer's JSON as `body`
 *  (e.g. `{ missing: true }`). */
async function answer(r: Response) {
  const j = await r.json().catch(() => ({}));
  if (!r.ok)
    throw Object.assign(new Error(`${j.error || r.statusText || 'Request failed'} (${r.status})`), {
      status: r.status,
      body: j,
    });
  return j;
}

/** Turn the browser's network failure into a message that says the server can't be reached. */
// fetch rejects with the browser's own words ("Failed to fetch", "NetworkError when…") when the server is down
function unreachable(e: unknown): never {
  if (e instanceof TypeError)
    throw new Error('Drawa’s server isn’t reachable. Is drawa still running in its terminal?');
  throw e;
}

export const api = <T>(path: string): Promise<T> => fetch(`/api/${path}`).catch(unreachable).then(answer);

/** POST JSON to the Go server; rejects with the server's error message. Sending a message takes over streaming for
 *  this tab. */
export async function post(path: string, body: object, keepalive = false) {
  if (path === 'send') takeOver(); // replies stream to the tab that owns this server: sending from here takes over
  return fetch(`/api/${path}`, {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify(body),
    keepalive, // it goes out even when the page is closing (64 KB at most)
  })
    .catch(unreachable)
    .then(answer);
}

export const q = encodeURIComponent;

/** Project files whose path matches query, best first (the server's fuzzy search); none when it fails. */
export const matchingFiles = (query: string) => api<string[]>(`files?q=${q(query)}`).catch(() => [] as string[]);

/** A file path as its name and the folder it's in ("" at the root, else ending in /). */
export function splitPath(path: string) {
  const cut = path.lastIndexOf('/');
  return { name: path.slice(cut + 1), folder: path.slice(0, cut + 1) };
}
