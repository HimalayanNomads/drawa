import type { InviteCode, ReplyCode } from '../../types/share';
import { decodeCode, encodeCode } from './codes';

/** Signaling carries the WebRTC offer to the guest and the answer back. Copy-paste is the only one today; a relay
 *  (a tiny server that only passes codes along) plugs in as another Signaler without touching the transport. */
export interface Signaler {
  /** The host's side: publish an invite, and wait for its guest's reply. */
  offer(invite: InviteCode): Promise<ReplyCode>;
  /** The guest's side: publish the reply to an invite. */
  answer(reply: ReplyCode): Promise<void>;
}

/** CopyPaste shows each code for the person to send by any channel they like, and asks for the code that comes back.
 *  `show(code)` displays an outgoing code; `ask()` resolves with what was pasted (rejects when they give up). */
export function copyPaste(show: (code: string) => void, ask: () => Promise<string>): Signaler {
  return {
    async offer(invite) {
      show(await encodeCode(invite));
      const reply = await decodeCode('reply', await ask());
      if (reply.guest !== invite.guest) throw new Error('That reply belongs to another invite.');
      return reply;
    },
    async answer(reply) {
      show(await encodeCode(reply));
    },
  };
}
