// How a sub-agent's run ended, read from what the CLI says, kept apart from the window code so it runs without a
// browser (agentstate.check.ts).
import { AgentState } from '../types/windows';

/** A background agent's task notification status: only a real error is a failure; one the CLI stopped or killed
 *  (a restart, an interrupt, Stop) didn't fail, it was stopped. */
export function endState(status: string) {
  if (status === 'completed') return AgentState.Done;
  return status === 'failed' ? AgentState.Failed : AgentState.Stopped;
}

/** The marker the CLI leaves in the conversation when you stop a turn: its own words, though it's sent as yours. */
export const isInterrupt = (text: string) => /^\[Request interrupted/.test(text.trim());

/** A foreground Agent call's result: an error result that only says the turn was interrupted is a stop. */
export function resultState(isError: boolean, text: string) {
  if (!isError) return AgentState.Done;
  return isInterrupt(text) ? AgentState.Stopped : AgentState.Failed;
}

/** The agent id a SendMessage result says it woke up ("resumedAgentId"), if it did. */
export const resumedId = (text: string) => /"resumedAgentId"\s*:\s*"([\w-]+)"/.exec(text)?.[1];
