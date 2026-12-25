// Paths from the server use /, also on Windows (C:/dir); an agent's own are written as its system does (C:\dir).

/** p relative to root, or unchanged when it's outside. */
export function relTo(root: string, p: string) {
  const top = `${root}/`;
  if (p?.startsWith(top)) return p.slice(top.length);
  const s = /^[a-z]:[\\/]/i.test(p ?? '') ? p.replaceAll('\\', '/') : ''; // Windows ignores case, the drive's too
  return s.toLowerCase().startsWith(top.toLowerCase()) ? s.slice(top.length) : p;
}

/** Whether a path from the server is absolute. */
export const isAbs = (p: string) => /^(\/|[a-z]:\/)/i.test(p);
