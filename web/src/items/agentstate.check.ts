// How a sub-agent's end is read. Run: cd web && pnpm dlx tsx src/items/agentstate.check.ts
import { AgentState } from '../types/windows';
import { endState, isInterrupt, resultState, resumedId } from './agentstate';

/** Throw unless `got` equals `want`. */
const eq = (got: unknown, want: unknown, what: string) => {
  if (got !== want) throw new Error(`${what}: got ${got}, want ${want}`);
};

eq(endState('completed'), AgentState.Done, 'a completed notification is done');
eq(endState('failed'), AgentState.Failed, 'a failed notification is a failure');
eq(endState('stopped'), AgentState.Stopped, 'a stopped notification is a stop');
eq(endState('killed'), AgentState.Stopped, 'a killed notification is a stop, not a failure');
eq(endState(''), AgentState.Stopped, 'no status is a stop');
eq(resultState(false, 'All done'), AgentState.Done, 'a result is done');
eq(resultState(true, 'Error: tool crashed'), AgentState.Failed, 'an error result is a failure');
eq(resultState(true, '[Request interrupted by user for tool use]'), AgentState.Stopped, 'an interrupt is a stop');
eq(
  resumedId('{"success":true,"message":"Resuming agent a67eecf","resumedAgentId":"a67eecf7b69e0b4c9"}'),
  'a67eecf7b69e0b4c9',
  'a SendMessage result names the agent it resumed',
);
eq(resumedId('{"success":true,"message":"Message sent"}'), undefined, 'a plain message resumes nothing');
eq(isInterrupt('[Request interrupted by user]'), true, 'the CLI marks a stopped turn');
eq(isInterrupt('Why does it say [Request interrupted by user]?'), false, 'your own words about it are yours');

console.log('agentstate: ok');
