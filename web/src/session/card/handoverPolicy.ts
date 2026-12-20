const start = '\n\n[Drawa handover context]\n';
const end = '\n[/Drawa handover context ';

/** Only use an actual future Unix timestamp from the CLI. */
export function getResetTime(value: unknown, now = Date.now() / 1000) {
  return typeof value === 'number' && Number.isFinite(value) && value > now && value < 100_000_000_000
    ? value
    : undefined;
}

/** Zero records a rejection whose provider did not report a reset. */
export function canUseFallback(blockedUntil?: number, now = Date.now() / 1000) {
  return blockedUntil === undefined || (blockedUntil > 0 && blockedUntil <= now);
}

export function includeHandover(prompt: string, history: string) {
  return `${prompt}${start}${history}${end}${history.length}]`;
}

export function hideHandover(prompt: string) {
  if (!prompt.endsWith(']')) return prompt;
  const footer = prompt.lastIndexOf(end);
  if (footer < 0) return prompt;
  const length = Number(prompt.slice(footer + end.length, -1));
  const boundary = footer - length - start.length;
  return Number.isSafeInteger(length) && length >= 0 && boundary >= 0 && prompt.startsWith(start, boundary)
    ? prompt.slice(0, boundary)
    : prompt;
}
