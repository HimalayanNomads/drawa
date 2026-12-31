import type { InviteCode, ReplyCode } from '../../types/share';

// Invite and reply codes are JSON, deflated, then base64url, behind a short prefix that says what they are. They're
// pasted by hand (chat, email): small enough for that, and anything else pasted in fails to decode with a clear error.

const PREFIX = { invite: 'drawa-invite.', reply: 'drawa-reply.' } as const;

async function squeeze(text: string) {
  const stream = new Blob([text]).stream().pipeThrough(new CompressionStream('deflate-raw'));
  const bytes = new Uint8Array(await new Response(stream).arrayBuffer());
  let binary = '';
  for (const byte of bytes) binary += String.fromCharCode(byte);
  return btoa(binary).replace(/\+/g, '-').replace(/\//g, '_').replace(/=+$/, '');
}

async function unsqueeze(code: string) {
  const binary = atob(code.replace(/-/g, '+').replace(/_/g, '/'));
  const bytes = Uint8Array.from(binary, char => char.charCodeAt(0));
  const stream = new Blob([bytes]).stream().pipeThrough(new DecompressionStream('deflate-raw'));
  return new Response(stream).text();
}

export async function encodeCode(code: InviteCode | ReplyCode) {
  return PREFIX[code.kind] + (await squeeze(JSON.stringify(code)));
}

/** Read a pasted code of the kind expected, or throw an error that says what's wrong with it. */
export async function decodeCode<K extends 'invite' | 'reply'>(
  kind: K,
  pasted: string,
): Promise<K extends 'invite' ? InviteCode : ReplyCode> {
  const text = pasted.replace(/\s+/g, '');
  const other = kind === 'invite' ? PREFIX.reply : PREFIX.invite;
  if (text.startsWith(other))
    throw new Error(kind === 'invite' ? 'That is a reply code: paste it on the host.' : 'That is an invite code.');
  if (!text.startsWith(PREFIX[kind])) throw new Error(`That isn’t a Drawa ${kind} code.`);
  let parsed: unknown;
  try {
    parsed = JSON.parse(await unsqueeze(text.slice(PREFIX[kind].length)));
  } catch {
    throw new Error(`The ${kind} code is damaged: copy it again in one piece.`);
  }
  const code = (parsed ?? {}) as Record<string, unknown>; // checked field by field below
  if (code.v !== 1 || code.kind !== kind || typeof code.sdp !== 'string' || typeof code.guest !== 'string')
    throw new Error(`The ${kind} code is from another version of Drawa.`);
  if (kind === 'invite' && (typeof code.token !== 'string' || typeof code.project !== 'string'))
    throw new Error('The invite code is missing its key: copy it again in one piece.');
  return code as unknown as K extends 'invite' ? InviteCode : ReplyCode;
}
