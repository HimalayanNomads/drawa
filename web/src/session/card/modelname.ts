// How a Claude model reads on the page: "Opus 5.5" rather than the CLI's alias (`opus`) or id (`claude-opus-5-5`).
// Kept free of DOM imports so modelname.check.ts runs under plain tsx.

import type { Model } from '../../lib/agents';

const cap = (s: string) => s.charAt(0).toUpperCase() + s.slice(1);

/** A Claude model id or alias as a name: ids format from their pattern, so new versions need no table; aliases take
 *  their version from the CLI's own model list (its description starts "Opus 5.5 · …"). `[1m]` adds " 1M". */
export function claudeName(id: string, models: Model[] = []): string {
  const base = id.replace(/\[1m\]$/i, ''),
    suffix = base === id ? '' : ' 1M';
  if (!base || base === 'default') return 'Default model';
  // claude-opus-5-5, claude-opus-5-5-20261101, claude-opus-5; older ids put the version first (claude-3-5-sonnet-…)
  const id1 = base.match(/^claude-([a-z]+)-(\d+)(?:-(\d{1,2}))?(?:-\d{8})?$/);
  const id0 = base.match(/^claude-(\d+)(?:-(\d{1,2}))?-([a-z]+)(?:-\d{8})?$/);
  const [family, major, minor] = id1 ? id1.slice(1) : id0 ? [id0[3], id0[1], id0[2]] : [];
  if (family) return `${cap(family)} ${major}${minor ? `.${minor}` : ''}${suffix}`;
  const entry = models.find(o => o.value === id) ?? models.find(o => o.value === base);
  if (!/^[a-z]+$/.test(base)) return entry?.displayName || id;
  const ver = entry?.description.match(new RegExp(`\\b${base}\\s+(\\d+(?:\\.\\d+)?)\\b`, 'i'));
  return `${cap(base)}${ver ? ` ${ver[1]}` : ''}${suffix}`; // no version: e.g. opusplan, or the list isn't in yet
}
