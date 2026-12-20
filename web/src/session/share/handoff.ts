import { menuSection } from '../../canvas/core/menu';
import { who } from '../../lib/agents';
import { post } from '../../lib/api';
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
  input.setAttribute('aria-label', 'Handoff Markdown');
  const sendButton = button(label, 'primary', async () => {
    if (!input.value.trim()) return toast('Enter the Markdown for this handoff.');
    if (handoffSize(input.value) > HANDOFF_BYTES) return toast('Shorten this handoff to 96 KiB or less.');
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
  const document = await handoffDocument(session);
  const select = make('select');
  select.setAttribute('aria-label', 'Send handoff to');
  for (const member of available) select.append(Object.assign(make('option', '', member.name), { value: member.id }));
  select.value = guest?.id ?? available[0].id;
  reviewMarkdown(
    'Hand off conversation',
    'Review the Markdown below. The selected guest receives it as the first message on a shared card.',
    document,
    'Hand off',
    async markdown => {
      const { id } = await post('share', { op: 'handoff', guest: select.value, markdown });
      limited = { id, session, until: until || session?.limitedUntil || session?.usageResetAt || 0 };
      toast(`Handoff sent to ${select.selectedOptions[0]?.textContent || 'the guest'}.`);
      await refreshShare();
    },
    select,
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

/** A card on this machine whose agent works on the host's project through its tools. */
export async function hostCard() {
  const project = shareState?.guest?.project ?? 'host';
  const session = newSession();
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

async function takeOver(id: string) {
  try {
    const { markdown } = await post('share', { op: 'handoff-context', id });
    if (incoming !== id) return;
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

onFeed('takeover', line => {
  incomingOffer?.remove();
  const id = String(line.id ?? '');
  if (!id || incoming === id) return;
  incoming = id;
  if (line.auto) return void takeOver(id);
  const asking = notice(
    `${line.project || 'The host'} shared a conversation for you to continue.`,
    button('Take it over', 'primary', () => {
      asking.remove();
      void takeOver(id);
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
      const document = await handoffDocument(session, true);
      reviewMarkdown(
        'Return the conversation',
        'Review the conversation before sharing it with the host.',
        document,
        'Send to host',
        async markdown => {
          await post('share', { op: 'handback-context', id: line.id, markdown });
          asking.remove();
          toast('Progress sent to the host.');
        },
      );
    }),
    button('Dismiss', '', () => asking.remove()),
  );
});

onFeed('handback', line => {
  const session = limited?.id === line.id ? limited?.session : undefined;
  const asking = notice(
    `${line.guest} shared their progress.`,
    button('Review progress', 'primary', () => {
      reviewMarkdown(
        'Review returned progress',
        'Review this conversation from your guest before sending it to your agent.',
        String(line.markdown),
        'Send to my agent',
        async markdown => {
          const target = session?.card.isConnected ? session : newSession();
          focus(target);
          if (
            !(await send(
              target,
              `Continue the original task using the guest’s progress below. Verify the current checkout and pending edits before proceeding.

${markdown}`,
            ))
          )
            throw new Error('The agent could not take this message. Try sending it again.');
          asking.remove();
          if (limited?.id === line.id) limited = undefined;
        },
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
