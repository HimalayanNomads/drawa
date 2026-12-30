// A card's windows and agents (canvas/core/windows.ts), and how they're saved with the layout (key 'windows'). The
// saved shapes are a public format: never reshape them.

/** Card Content: where the windows and agents a session card makes open (canvas/core/cardcontent.ts). The values are
 *  what ~/.drawa/config.json and the saved layout hold: never change one. */
export enum CardContent {
  /** onto the canvas, in the card's lane (as before the setting) */
  External = 'external',
  /** inside the card, as tabs behind its chat */
  Inline = 'inline',
}

/** What a card's sub-agent is doing. */
export enum AgentState {
  Running = 'running',
  Background = 'background',
  Done = 'done',
  /** ended without a result: its process went away (a restart), an interrupt or Stop; a message can resume it */
  Stopped = 'stopped',
  Failed = 'failed',
}

/** What a session is doing, in the order the Sessions list shows them. */
export enum SessionGroup {
  NeedsYou = 'Needs you',
  /** its turn ended on an error, and not looked at yet */
  Failed = 'Failed',
  Working = 'Working',
  /** finished, and not looked at yet */
  Done = 'Done',
  Idle = 'Idle',
  PutAway = 'Put away',
}

/** One sub-agent, as items/agent.ts reports it to the controller. */
export type AgentReport = {
  /** the session card that ran it */
  card: HTMLElement;
  /** its window (off the page while parked) */
  window: HTMLElement;
  state: AgentState;
  /** when it started (ms since the epoch); 0: replayed, unknown */
  startedAt: number;
  /** when it finished, if it has and that's known */
  endedAt?: number;
  /** brings its window back and into view (`show` false: back only, the view stays put) */
  open: (show?: boolean) => void;
  /** stops it, while it runs in the background and its card's agent can (false: that failed) */
  stop?: () => Promise<boolean>;
};

/** One card's windows as saved: every window's id in the order made, the ones inside the card, the tab showing. */
export type SavedCardWindows = {
  windows: string[];
  inside: string[];
  shown?: string;
};

/** Every card's windows, by the card's id. */
export type SavedWindows = Record<string, SavedCardWindows>;
