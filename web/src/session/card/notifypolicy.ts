// Pure decision logic for browser notifications (kept DOM-free so .check.ts can run it under Node).
import { AttentionMode, CompletionMode } from '../../types/prefs';

export type NotifyKind = 'finished' | 'attention';
export type PermissionState = 'granted' | 'denied' | 'default' | 'unsupported';

export interface BrowserNotifyDecision {
  kind: NotifyKind;
  away: boolean;
  whenAway: boolean;
  switchOn: boolean;
  permission: PermissionState;
  completion: CompletionMode;
  attention: AttentionMode;
}

/** Absent localStorage key defaults to ON so existing users keep their current behaviour. */
export function browserEnabledFromStorage(raw: string | null): boolean {
  return raw !== '0';
}

/** Whether a browser notification should fire for the given event and settings. */
export function shouldBrowserNotify(input: BrowserNotifyDecision): boolean {
  if (input.whenAway && !input.away) return false;
  if (!input.switchOn) return false;
  if (input.permission !== 'granted') return false;
  if (input.kind === 'finished') return input.completion !== CompletionMode.None;
  return input.attention !== AttentionMode.None;
}
