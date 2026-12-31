import { menuSection } from '../../canvas/core/menu';
import { type Agent, installed, lastAgent, who } from '../../lib/agents';
import { api, post, q } from '../../lib/api';
import { button, iconButton, LUCIDE, make, notice, saveFile, toast } from '../../lib/dom';
import { enhance } from '../../lib/select';
import { save } from '../../lib/store';
import { browserId, ownsServer } from '../../lib/tabs';
import type { Session } from '../../types/session';
import type { FeedLine, ShareGuest } from '../../types/share';
import { offerGuests, refreshFallbackPicker } from '../card/backendpicker';
import { getResetTime } from '../card/handoverPolicy';
import { reload, worksElsewhere } from '../card/history';
import { onUsageLimit, send } from '../card/live';
import { hostDialog } from '../card/remoteForm';
import { renderCard } from '../card/render';
import { addSessionHeaderAction, cards, closeSession, focus, newSession } from '../card/session';
import { HANDOFF_BYTES, handoffDocument, takeoverHeading } from './handoffDocument';
import { connectedGuests, hosting, onFeed, onShareChange, refreshShare, shareState } from './state';
import { handoffSize } from './transcript';

const PREDICT_AT = 0.9;

/** The card whose work was handed to a guest. It's kept with the card: the page may reload before the work is back. */
const handedOff = (id?: unknown) =>
  cards.find(card => card.handedOff && (id ? card.handedOff.id === id : !returned.has(card.handedOff.id)));
const returned = new Set<unknown>(); // handoffs that came back: their cards are left out above until you've looked
function settleHandoff(id?: unknown) {
  const card = handedOff(id);
  if (!card) return;
  card.handedOff = undefined;
  save();
}
let offer: HTMLElement | undefined;
let incoming: string | undefined;
let incomingOffer: HTMLElement | undefined;
let holding: Session | undefined;
let fetching: HTMLElement | undefined; // "stay online", until the guest has the offline copy
const predicted = new Set<string>();
const actions = new WeakMap<Session, HTMLButtonElement>();

const dismiss = () => {
  offer?.remove();
  offer = undefined;
};
const firstGuest = () => connectedGuests()[0];
const canHandOffToGuest = (session: Session) => !worksElsewhere(session) && !!firstGuest();

function handoffButton(session: Session) {
  const action = iconButton(LUCIDE.users, 'Hand off this conversation', () => void handOff(session));
  action.hidden = !canHandOffToGuest(session);
  actions.set(session, action);
  return action;
}

export function startHandoff() {
  addSessionHeaderAction(handoffButton);
  onShareChange(() => {
    refreshButtons();
    offerGuests(hosting(), cards);
  });
}

function refreshButtons() {
  for (const session of cards) {
    const action = actions.get(session);
    if (action) action.hidden = !canHandOffToGuest(session);
  }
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
  if (session && worksElsewhere(session))
    return toast('This conversation is about another host’s project: it stays with you.');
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
  const { active, returning, guests } = shareState!.host;
  const holder = guests?.find(member => member.id === (active || returning));
  if (holder)
    fields.append(
      make(
        'p',
        'share-error',
        active
          ? `${holder.name} is still working on what you handed off before. Handing this off replaces it, and their progress can’t come back. To keep it, take the work back first and wait for their progress.`
          : `${holder.name} hasn’t sent their progress on what you took back. Hand this off now, and it can’t come any more.`,
      ),
    );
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
      settleHandoff(); // one at a time
      if (session) {
        session.handedOff = { id, until: until || session.limitedUntil || session.usageResetAt || 0 };
        save();
      }
      const name = select.selectedOptions[0]?.textContent || 'the guest';
      fetching?.remove();
      if (offline.checked)
        fetching = notice(
          `Stay online: ${name} has to accept the handoff and fetch the copy. Drawa tells you when they have it.`,
          button('OK', '', () => fetching?.remove()),
        );
      else toast(`Handoff sent to ${name}.`);
      await refreshShare();
    },
    fields,
  );
  enhance(select);
}

onFeed('snapshot-taken', line => {
  fetching?.remove();
  fetching = notice(
    `${line.guest} has the copy: you can go offline now.`,
    button('OK', '', () => fetching?.remove()),
  );
});

onFeed('handoff-declined', line => {
  settleHandoff(line.id);
  fetching?.remove();
  fetching = notice(
    `${line.guest} declined the handoff: the work is still yours.`,
    button('OK', '', () => fetching?.remove()),
  );
});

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
  if (switched) return;
  if (session.guestFallback && !worksElsewhere(session) && !firstGuest())
    return toast(`“${session.title}” reached its limit, and no guest is connected to hand it to.`);
  if (!canHandOffToGuest(session)) return;
  if (shareState?.host.active) {
    // one at a time: a second handoff would replace the first, and lose what that guest has done
    if (session.guestFallback)
      toast(`“${session.title}” reached its limit, and a guest already has other work of yours.`);
    return;
  }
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
  const session = shareState?.host.active ? handedOff() : undefined;
  if (session?.handedOff?.until && now > session.handedOff.until) {
    session.handedOff.until = 0; // offer once
    save();
    dismiss();
    offer = notice(
      `${who(session.backend)}’s usage limit has reset. Take the work back for “${session.title}”?`,
      button('Take it back', 'primary', () => void handBack()),
      button('Not now', '', dismiss),
    );
    return;
  }
  if (shareState?.host.active || offer || !firstGuest()) return;
  for (const session of cards) {
    if (worksElsewhere(session) || (session.usageUtil ?? 0) < PREDICT_AT || !session.pending) continue;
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
  session.host = shareState?.guest?.host;
  refreshFallbackPicker(session);
  refreshButtons();
  session.title = `${project} (shared)`;
  session.log
    .querySelector('.empty > p')
    ?.replaceChildren(
      `${who(session.backend)} works on ${project}, the host’s project: reads, searches, edits and commands run on their machine, and edits wait for their approval.`,
    );
  renderCard(session);
  focus(session);
  session.ta.focus({ preventScroll: true });
  await post('share', { op: 'card', cid: session.cid }).catch(error => {
    closeSession(session); // without the host's tools it's of no use
    throw error;
  });
  return session;
}

async function takeOver(id: string, offline = false, asked = false) {
  try {
    const { markdown, taken } = await post('share', { op: 'handoff-context', id, browser: browserId });
    if (incoming !== id) return;
    if (taken) {
      incoming = undefined;
      if (asked) toast('Another browser of yours has this one: take it over there, or close that browser first.');
      return;
    }
    if (offline) return void (await takeOffline(id, markdown));
    const session = await hostCard();
    if (incoming !== id) return;
    holding = session;
    session.handoff = id;
    save();
    handled(id, session.cid);
    const prompt = `${takeoverHeading}

Pick up the work described below. Use drawa_host for files, searches, edits, and commands on the host’s live project. Check the current files and pending changes before continuing.

${markdown}`;
    if (!(await send(session, prompt))) session.ta.value = prompt;
  } catch (error) {
    toast(`Couldn’t open the handoff: ${(error as Error).message}`);
    if (incoming !== id) return;
    // still on offer: asked again (never taken on its own a second time)
    incoming = undefined;
    failedOnce.add(id);
    await refreshShare();
  }
}
const failedOnce = new Set<string>();

/** Tell this Drawa's server a takeover or release is dealt with, so a reloaded page doesn't ask about it again. */
const handled = (id: string, cid = '') => void post('share', { op: 'handled', id, cid }).catch(() => {});

function nameOffline(session: Session, project: string) {
  session.title = `${project} (offline copy)`;
  session.log
    .querySelector('.empty > p')
    ?.replaceChildren(
      `${who(session.backend)} works in a copy of ${project} on this machine, so the host can go offline. Send the changes back from Multiplayer once you’re connected again.`,
    );
  renderCard(session);
  focus(session);
}

/** Carry on work taken offline: its card, or a new one in the same copy with its last conversation. */
export async function openOffline(work: { id: string; card: string; project: string }) {
  const open = cards.find(card => card.cid === work.card);
  if (open) return focus(open);
  const session = newSession({ backend: agentFor(agent => agent.ownDir, 'Claude Code') });
  session.offline = true;
  session.handoff = work.id;
  refreshFallbackPicker(session);
  refreshButtons();
  try {
    const { sid, brief } = await post('share', { op: 'offline-open', id: work.id, cid: session.cid });
    if (sid) {
      session.sid = sid;
      await reload(session);
    } else session.ta.value = `${takeoverHeading}\n\n${brief}`;
  } catch (error) {
    closeSession(session);
    throw error;
  }
  nameOffline(session, work.project);
  save();
}

/** The host is going offline: unpack its snapshot on this machine and start a card that works in that copy. */
async function takeOffline(id: string, brief: string) {
  const project = shareState?.guest?.project ?? 'host';
  const session = newSession({ backend: agentFor(agent => agent.ownDir, 'Claude Code') });
  session.offline = true;
  refreshFallbackPicker(session);
  refreshButtons();
  const { dir, skipped } = await post('share', { op: 'handoff-offline', id, cid: session.cid }).catch(error => {
    closeSession(session); // without the copy, there's nowhere for it to work
    throw error;
  });
  holding = session;
  session.handoff = id;
  handled(id, session.cid);
  nameOffline(session, project);
  const left =
    Array.isArray(skipped) && skipped.length
      ? `\n\nLeft out of the copy (too big, a link, a repository of its own, or settings that run code): ${skipped.slice(0, 40).join(', ')}${skipped.length > 40 ? ` and ${skipped.length - 40} more` : ''}.`
      : '';
  const prompt = `${takeoverHeading}

The host handed this work over and may be offline. You are in a local copy of their project at ${dir} (one git commit holds it as received). Work here with your own tools. Don't push anywhere: when you're done, the user sends the changes back to the host for review.${left}

${brief}`;
  if (!(await send(session, prompt))) session.ta.value = prompt;
}

function offerTakeover(line: FeedLine) {
  const id = String(line.id ?? '');
  if (!id || incoming === id) return;
  incomingOffer?.remove();
  incoming = id;
  const offline = line.offline === true;
  // back with a new code: the host tells again what this guest holds, and a card here has it already
  const mine = cards.find(card => card.shared && card.handoff === id);
  if (mine) {
    holding = mine;
    return handled(id, mine.cid);
  }
  if (line.auto && !offline && !failedOnce.has(id)) return void takeOver(id);
  const asking = notice(
    offline
      ? `${line.project || 'The host'} is going offline and handed you their work, with a copy of the files you can read.`
      : `${line.project || 'The host'} shared a conversation for you to continue.`,
    button('Take it over', 'primary', () => {
      asking.remove();
      void takeOver(id, offline, true);
    }),
    button('Decline', '', async () => {
      asking.remove();
      try {
        await post('share', { op: 'decline', id });
      } catch (error) {
        toast(`Couldn’t tell the host you declined: ${(error as Error).message}`);
        if (incoming !== id) return;
        incoming = undefined; // still theirs as far as the host knows: asked again
        failedOnce.add(id);
        await refreshShare();
      }
    }),
  );
  incomingOffer = asking;
}
onFeed('takeover', offerTakeover);

let released = '';
let asksProgress: HTMLElement | undefined;
function offerRelease(line: FeedLine) {
  if (line.id && released === line.id) return;
  released = String(line.id ?? '');
  incoming = undefined;
  incomingOffer?.remove();
  asksProgress?.remove();
  // this page may have reloaded, and the link may be a new one that knows no card
  const session =
    (line.id && cards.find(card => card.handoff === line.id)) ||
    (holding?.handoff ? holding : cards.find(card => card.handoff && card.cid === shareState?.guest?.card));
  holding = undefined;
  if (session?.pending || session?.bg) session.stopBtn.click();
  if (!session || !line.id) {
    if (line.id) handled(line.id);
    return toast(line.reason || 'The host took the work back.');
  }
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
          handled(line.id);
          toast('Progress sent to the host.');
        },
      );
    }),
    button('Dismiss', '', () => {
      asking.remove();
      handled(line.id);
    }),
  );
  asksProgress = asking;
}
onFeed('release', offerRelease);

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

function offerReturn(line: FeedLine) {
  if (returned.has(line.id)) return;
  returned.add(line.id);
  const done = () => void post('share', { op: 'returned-handled', id: line.id }).catch(() => {});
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
          const target = handedOff(line.id) ?? newSession();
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
          done();
          settleHandoff(line.id);
        },
        share?.field,
      );
    }),
    button('Dismiss', '', () => {
      asking.remove();
      done();
      settleHandoff(line.id);
    }),
  );
}
onFeed('handback', offerReturn);

// what came while no page was looking (a reload, a closed tab) is in the state until it's dealt with
onShareChange(() => {
  if (!ownsServer()) return; // one tab asks: the one the feed reaches
  const pending = shareState?.guest?.pending;
  if (pending?.type === 'takeover') offerTakeover(pending);
  else if (incomingOffer?.isConnected) {
    // another browser of yours took it, or the host took it back
    incomingOffer.remove();
    incoming = undefined;
  }
  if (pending?.type === 'release') offerRelease(pending);
  for (const line of shareState?.host.returned ?? []) offerReturn(line);
});

// offline work sent back: each file's outcome comes on its own, so the refused ones are gathered into one notice
let refused: string[] = [];
let refusedNotice: HTMLElement | undefined;
onFeed('offline-return', line => {
  if (!line.failed) return;
  refused.push(`${line.path} (${line.text})`);
  refusedNotice?.remove();
  const more = refused.length > 8 ? ` and ${refused.length - 8} more` : '';
  refusedNotice = notice(
    `Not written on the host: ${refused.slice(0, 8).join('; ')}${more}.`,
    button('OK', '', () => {
      refusedNotice?.remove();
      refused = [];
    }),
  );
});

onFeed('kicked', line => {
  incoming = undefined;
  incomingOffer?.remove();
  holding = undefined;
  toast(`The host ended your connection${line.reason ? `: ${line.reason}` : '.'}`);
  void refreshShare();
});
