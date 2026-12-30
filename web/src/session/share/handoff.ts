import { menuSection } from '../../canvas/core/menu';
import { type Agent, installed, lastAgent, who } from '../../lib/agents';
import { api, post, q } from '../../lib/api';
import { button, iconButton, LUCIDE, make, notice, saveFile, toast } from '../../lib/dom';
import { enhance } from '../../lib/select';
import type { Session } from '../../types/session';
import type { ShareGuest } from '../../types/share';
import { refreshFallbackPicker } from '../card/backendpicker';
import { getResetTime } from '../card/handoverPolicy';
import { onUsageLimit, send } from '../card/live';
import { hostDialog } from '../card/remoteForm';
import { renderCard } from '../card/render';
import { addSessionHeaderAction, cards, focus, newSession } from '../card/session';
import { HANDOFF_BYTES, handoffDocument, handoffSize, takeoverHeading } from './handoffDocument';
import { connectedGuests, hosting, onFeed, onShareChange, refreshShare, shareState } from './state';

const PREDICT_AT = 0.9;

interface Limited {
  id: string;
  session?: Session;
  until: number;
}
let limited: Limited | undefined;
let offer: HTMLElement | undefined;
let incoming: string | undefined;
let incomingOffer: HTMLElement | undefined;
let holding: Session | undefined;
const predicted = new Set<string>();
const actions = new WeakMap<Session, HTMLButtonElement>();

const dismiss = () => {
  offer?.remove();
  offer = undefined;
};
const firstGuest = () => connectedGuests()[0];
const canHandOffToGuest = (session: Session) => !session.shared && !!firstGuest();

function handoffButton(session: Session) {
  const action = iconButton(LUCIDE.users, 'Hand off this conversation', () => void handOff(session));
  action.hidden = !canHandOffToGuest(session);
  actions.set(session, action);
  return action;
}

export function startHandoff() {
  addSessionHeaderAction(handoffButton);
  onShareChange(() => {
    for (const session of cards) {
      const action = actions.get(session);
      if (action) action.hidden = !canHandOffToGuest(session);
    }
  });
}

menuSection('Multiplayer', elements => {
  const session = elements.length === 1 && cards.find(card => card.card === elements[0]);
  return session && canHandOffToGuest(session)
    ? [{ label: 'Hand off conversation…', run: () => void handOff(session) }]
    : [];
});

function reviewMarkdown(
  title: string,
  description: string,
  document: string,
  label: string,
  submit: (markdown: string) => Promise<void>,
  field?: HTMLElement,
) {
  const dialog = hostDialog(title, 'share-handoff');
  const input = make('textarea', 'share-code');
  input.rows = 16;
  input.value = document;
  input.setAttribute('aria-label', 'Handoff brief');
  const sendButton = button(label, 'primary', async () => {
    if (!input.value.trim()) return toast('Enter the brief for this handoff.');
    if (handoffSize(input.value) > HANDOFF_BYTES) return toast('Shorten this brief to 16 KiB or less.');
    sendButton.disabled = true;
    try {
      await submit(input.value.trim());
      dialog.close();
    } catch (error) {
      toast((error as Error).message);
    } finally {
      sendButton.disabled = false;
    }
  });
  const row = make('div', 'row');
  row.append(
    button('Cancel', '', () => dialog.close()),
    button('Download Markdown', '', () => saveFile(new Blob([input.value], { type: 'text/markdown' }), 'handoff.md')),
    sendButton,
  );
  dialog.append(make('p', '', description));
  if (field) dialog.append(field);
  dialog.append(input, row);
  dialog.showModal();
}

export async function handOff(session?: Session, guest?: ShareGuest, until = 0) {
  const available = connectedGuests();
  if (!available.length) return toast('Connect a guest in Multiplayer before handing off.');
  dismiss();
  const { brief, transcript } = await handoffDocument(session);
  const select = make('select');
  select.setAttribute('aria-label', 'Send handoff to');
  for (const member of available) select.append(Object.assign(make('option', '', member.name), { value: member.id }));
  select.value = guest?.id ?? available[0].id;
  const offline = make('input');
  offline.type = 'checkbox';
  const offlineRow = make('label', 'share-check-row');
  offlineRow.append(
    offline,
    'I’m going offline: give the guest a copy of the files their role can read (never denied files or git history), to work on without me',
  );
  const fields = make('div');
  fields.append(select, offlineRow);
  reviewMarkdown(
    'Hand off conversation',
    'Review the brief below: the guest’s agent starts from it. The whole conversation goes with it, for the agent to read only when the brief leaves something out.',
    brief,
    'Hand off',
    async edited => {
      const { id } = await post('share', {
        op: 'handoff',
        guest: select.value,
        brief: edited,
        transcript,
        offline: offline.checked,
      });
      limited = { id, session, until: until || session?.limitedUntil || session?.usageResetAt || 0 };
      toast(`Handoff sent to ${select.selectedOptions[0]?.textContent || 'the guest'}.`);
      await refreshShare();
    },
    fields,
  );
  enhance(select);
}

export async function handBack() {
  dismiss();
  try {
    await post('share', { op: 'handback' });
    toast('The guest can now send their conversation back.');
    await refreshShare();
  } catch (error) {
    toast(`Couldn’t take the work back: ${(error as Error).message}`);
  }
}

function offerHandoff(session: Session, text: string, until = 0) {
  const guest = firstGuest();
  if (!guest) return;
  dismiss();
  offer = notice(
    text,
    button(`Hand off to ${guest.name}`, 'primary', () => void handOff(session, guest, until)),
    button('Not now', '', dismiss),
  );
}

onUsageLimit((session, resetsAt, switched) => {
  if (switched || !canHandOffToGuest(session)) return;
  offerHandoff(
    session,
    `${who(session.backend)} reached its usage limit on “${session.title}”.`,
    getResetTime(resetsAt),
  );
});

// once a minute: predicted limits, and limits that have reset
setInterval(() => {
  if (!hosting()) return;
  const now = Date.now() / 1000;
  if (limited?.session && shareState?.host.active && limited.until && now > limited.until) {
    const session = limited.session;
    limited.until = 0; // offer once
    dismiss();
    offer = notice(
      `${who(session.backend)}’s usage limit has reset. Take the work back for “${session.title}”?`,
      button('Take it back', 'primary', () => void handBack()),
      button('Not now', '', dismiss),
    );
    return;
  }
  if (shareState?.host.active || offer) return;
  for (const session of cards) {
    if (session.shared || (session.usageUtil ?? 0) < PREDICT_AT || !session.pending) continue;
    const window5h = `${session.cid}:${session.usageResetAt ?? ''}`;
    if (predicted.has(window5h)) continue;
    predicted.add(window5h);
    const used = Math.round((session.usageUtil ?? 0) * 100);
    offerHandoff(
      session,
      `${who(session.backend)} has used ${used}% of its 5-hour limit on “${session.title}”.`,
      session.usageResetAt,
    );
    return;
  }
}, 60_000);

/** The agent a multiplayer card starts with: your usual one if it can do this, else the first installed one that can. */
function agentFor(can: (agent: Agent) => boolean | undefined, needs: string) {
  const able = installed().filter(can);
  const agent = able.find(({ name }) => name === lastAgent()) ?? able[0];
  if (!agent) throw new Error(`Install ${needs} to work on a host’s project.`);
  return agent.name;
}

/** A card on this machine whose agent works on the host's project through its tools. */
export async function hostCard() {
  const project = shareState?.guest?.project ?? 'host';
  const session = newSession({ backend: agentFor(agent => agent.shared, 'Claude Code or Codex') });
  session.shared = true;
  refreshFallbackPicker(session);
  const action = actions.get(session);
  if (action) action.hidden = true;
  session.title = `${project} (shared)`;
  session.log
    .querySelector('.empty > p')
    ?.replaceChildren(
      `${who(session.backend)} works on ${project}, the host’s project: reads, searches, edits and commands run on their machine, and edits wait for their approval.`,
    );
  renderCard(session);
  focus(session);
  session.ta.focus({ preventScroll: true });
  await post('share', { op: 'card', cid: session.cid });
  return session;
}

async function takeOver(id: string, offline = false) {
  try {
    const { markdown } = await post('share', { op: 'handoff-context', id });
    if (incoming !== id) return;
    if (offline) return void (await takeOffline(id, markdown));
    const session = await hostCard();
    if (incoming !== id) return;
    holding = session;
    const prompt = `${takeoverHeading}

Pick up the work described below. Use drawa_host for files, searches, edits, and commands on the host’s live project. Check the current files and pending changes before continuing.

${markdown}`;
    if (!(await send(session, prompt))) session.ta.value = prompt;
  } catch (error) {
    toast(`Couldn’t open the handoff: ${(error as Error).message}`);
  }
}

/** The host is going offline: unpack its snapshot on this machine and start a card that works in that copy. */
async function takeOffline(id: string, brief: string) {
  const project = shareState?.guest?.project ?? 'host';
  const session = newSession({ backend: agentFor(agent => agent.ownDir, 'Claude Code') });
  session.offline = true;
  refreshFallbackPicker(session);
  const { dir, skipped } = await post('share', { op: 'handoff-offline', id, cid: session.cid });
  session.title = `${project} (offline copy)`;
  session.log
    .querySelector('.empty > p')
    ?.replaceChildren(
      `${who(session.backend)} works in a copy of ${project} on this machine, so the host can go offline. Send the changes back from Multiplayer once you’re connected again.`,
    );
  renderCard(session);
  focus(session);
  const left =
    Array.isArray(skipped) && skipped.length ? `\n\nLeft out of the copy for size: ${skipped.join(', ')}.` : '';
  const prompt = `${takeoverHeading}

The host handed this work over and may be offline. You are in a local copy of their project at ${dir} (one git commit holds it as received). Work here with your own tools. Don't push anywhere: when you're done, the user sends the changes back to the host for review.${left}

${brief}`;
  if (!(await send(session, prompt))) session.ta.value = prompt;
}

onFeed('takeover', line => {
  incomingOffer?.remove();
  const id = String(line.id ?? '');
  if (!id || incoming === id) return;
  incoming = id;
  const offline = line.offline === true;
  if (line.auto && !offline) return void takeOver(id);
  const asking = notice(
    offline
      ? `${line.project || 'The host'} is going offline and handed you their work, with a copy of the files you can read.`
      : `${line.project || 'The host'} shared a conversation for you to continue.`,
    button('Take it over', 'primary', () => {
      asking.remove();
      void takeOver(id, offline);
    }),
    button('Decline', '', () => asking.remove()),
  );
  incomingOffer = asking;
});

onFeed('release', line => {
  incoming = undefined;
  incomingOffer?.remove();
  const session = holding;
  holding = undefined;
  if (session?.pending || session?.bg) session.stopBtn.click();
  if (!session || !line.id) return toast(line.reason || 'The host took the work back.');
  const asking = notice(
    'The host is ready to take the work back.',
    button('Share progress', 'primary', async () => {
      const { brief, transcript } = await handoffDocument(session, true);
      reviewMarkdown(
        'Return the conversation',
        'Review the brief before sharing it with the host. The whole conversation goes with it, for their agent to read only if needed.',
        brief,
        'Send to host',
        async edited => {
          await post('share', { op: 'handback-context', id: line.id, brief: edited, transcript });
          asking.remove();
          toast('Progress sent to the host.');
        },
      );
    }),
    button('Dismiss', '', () => asking.remove()),
  );
});

/** The guest's whole conversation, to read before your agent may: it's text someone else wrote, so that's off until you
 *  tick it, and stays off when it can't be shown whole. */
async function returnedConversation(path: string) {
  const file = await api<{ text: string | null; cut?: boolean }>(`file?path=${q(path)}`).catch(() => undefined);
  const field = make('div');
  if (!file?.text || file.cut) {
    field.append(make('p', 'share-hint', `The guest’s whole conversation can’t be shown here. It’s saved in ${path}.`));
    return { field, shown: false, allowed: () => false };
  }
  const allow = make('input');
  allow.type = 'checkbox';
  const row = make('label', 'share-check-row');
  row.append(allow, 'Let my agent read the guest’s whole conversation too');
  const conversation = make('textarea', 'share-code');
  conversation.rows = 8;
  conversation.readOnly = true;
  conversation.value = file.text;
  conversation.setAttribute('aria-label', 'The guest’s whole conversation');
  field.append(conversation, row);
  return { field, shown: true, allowed: () => allow.checked };
}

onFeed('handback', line => {
  const session = limited?.id === line.id ? limited?.session : undefined;
  const asking = notice(
    `${line.guest} shared their progress.`,
    button('Review progress', 'primary', async () => {
      const share = line.transcript ? await returnedConversation(line.transcript) : undefined;
      reviewMarkdown(
        'Review returned progress',
        `${share?.shown ? 'The guest’s whole conversation is first, then the brief. ' : ''}Review the brief from your guest before sending it to your agent.`,
        String(line.markdown),
        'Send to my agent',
        async markdown => {
          const target = session?.card.isConnected ? session : newSession();
          focus(target);
          const rest = share?.allowed()
            ? `\n\nThe guest’s whole conversation is in ${line.transcript}. Read it only for detail the brief leaves out.`
            : '';
          if (
            !(await send(
              target,
              `Continue the original task using the guest’s progress below. Verify the current checkout and pending edits before proceeding.${rest}

${markdown}`,
            ))
          )
            throw new Error('The agent could not take this message. Try sending it again.');
          asking.remove();
          if (limited?.id === line.id) limited = undefined;
        },
        share?.field,
      );
    }),
    button('Dismiss', '', () => asking.remove()),
  );
});

onFeed('kicked', line => {
  incoming = undefined;
  incomingOffer?.remove();
  holding = undefined;
  toast(`The host ended your connection${line.reason ? `: ${line.reason}` : '.'}`);
  void refreshShare();
});
