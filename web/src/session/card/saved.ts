// How the canvas knows session cards: saved with the layout (open cards by transcript id, which one had focus, the
// arrows to items their agent made or edited), removable as part of a selection, and referable (dropped on another
// card's message box, a conversation goes along as context). Imported by session.ts for these registrations.
import { ownCardContent, setCardContent } from '../../canvas/core/cardcontent';
import { byIds, onCanvas, type Rect, savedRect } from '../../canvas/core/items';
import { openedAlone } from '../../canvas/core/owntab';
import { centerOn, fit } from '../../canvas/core/placement';
import { referable } from '../../canvas/core/refs';
import { removable } from '../../canvas/core/select';
import { setTitle } from '../../canvas/core/window';
import { itemLinks, link } from '../../canvas/graph/graph';
import { who } from '../../lib/agents';
import { api } from '../../lib/api';
import { phone } from '../../lib/dom';
import { only } from '../../lib/only';
import { each, onSave, persist, saveSoon } from '../../lib/store';
import { saving } from '../../lib/tabs';
import { type Session, TurnEnd } from '../../types/session';
import type { CardContent } from '../../types/windows';
import { hasDraft } from '../composer/drafts';
import { reportOf } from '../stream/notices';
import { type CardSettings, onCardNews, tellOtherTab } from './alone';
import { refreshFallbackPicker } from './backendpicker';
import { setEffort, setModel } from './gen';
import { selectBackend } from './handover';
import { loadSessions, restoreSegments, resume, sessionPath } from './history';
import { attach, endedWhileClosed } from './live';
import { setMode } from './mode';
import { renderCard } from './render';
import { cards, clearSession, closeSession, cur, focus, newSession } from './session';

/* ---------- saved with the canvas: open cards (by transcript id) and which one had focus ---------- */
// A card still waiting for its first reply has no transcript id yet: it's saved by its process (cid) alone and, after a
// reload, rebuilt from the process's output from the start (live.ts reads from line 0 when n is 0). So is a new card
// with a draft in its box (drafts.ts): it has no process, and reads as such.
type Routing = Pick<
  Session,
  | 'fallback'
  | 'guestFallback'
  | 'segments'
  | 'standbyUntil'
  | 'limitedUntil'
  | 'switching'
  | 'shared'
  | 'host'
  | 'handoff'
  | 'handedOff'
  | 'offline'
>;
type SavedCard = Rect &
  Routing & {
    id?: string;
    title: string;
    cid?: string;
    mode?: string;
    model?: string;
    effort?: string;
    backend?: string;
    content?: CardContent; // the card's own Card Content choice (none: as in Settings)
    state?: string;
    at?: number; // when it got into that state
  }; // no backend: claude
persist(
  'cards',
  () =>
    cards
      .filter(
        S =>
          S.sid ||
          S.pending ||
          S.fallback ||
          S.guestFallback ||
          S.switching ||
          S.shared ||
          S.offline ||
          S.segments?.length ||
          hasDraft(S) ||
          openedAlone.has(S.cid),
      )
      .map(
        (S): SavedCard => ({
          id: S.sid ?? undefined,
          title: S.title,
          cid: S.cid,
          mode: S.mode,
          model: S.model,
          effort: S.effort,
          backend: S.backend === 'claude' ? undefined : S.backend,
          fallback: S.fallback,
          guestFallback: S.guestFallback,
          segments: S.segments,
          standbyUntil: S.standbyUntil,
          limitedUntil: S.limitedUntil,
          switching: S.switching,
          shared: S.shared || undefined,
          host: S.host,
          handoff: S.handoff,
          handedOff: S.handedOff,
          offline: S.offline || undefined,
          content: ownCardContent(S.card),
          state: S.card.dataset.state,
          at: Number(S.card.dataset.at) || undefined,
          ...savedRect(S.card),
        }),
      ),
  async (list: SavedCard[], all) => {
    // every transcript is fetched at once; they're replayed in order as they arrive
    if (!Array.isArray(list)) throw new Error('not a list');
    const got = new Map(
      list
        .filter(c => c?.id)
        .map(c => {
          const p = api(sessionPath(c.id!, c.backend));
          p.catch(() => {}); // handled when its card is replayed
          return [c.id!, p] as const;
        }),
    );
    let bad: unknown; // one bad entry doesn't stop the rest; rethrown at the end so the slice is kept as saved
    for (const c of list)
      try {
        if (!c.id) {
          if (!c.cid) continue;
          const S = newSession({ rect: c, cid: c.cid, backend: c.backend ?? 'claude' });
          S.title = c.title;
          S.n = 0;
          setMode(S, c.mode ?? 'default', false);
          // layouts saved before model/effort were per card carry one global model choice (all.model); effort is new, no legacy key
          setModel(S, c.model ?? all.model ?? '');
          setEffort(S, c.effort ?? '');
          setRouting(S, c);
          setCardContent(S.card, c.content, false);
          setState(S, c);
          if (S.segments?.length) await restoreSegments(S);
          renderCard(S);
          continue;
        }
        const p = got.get(c.id);
        got.delete(c.id); // replayed cards let go of their transcript: a long restore doesn't hold every one till the end
        await resume({ ...c, id: c.id, backend: c.backend ?? 'claude' }, c, { got: p, quiet: true, where: c });
        // layouts saved before modes were per card carry one global mode (all.mode)
        const S = cards.find(s => s.sid === c.id);
        if (S) {
          setMode(S, c.mode ?? all.mode ?? 'default', false);
          setModel(S, c.model ?? all.model ?? '');
          setEffort(S, c.effort ?? '');
          setRouting(S, c);
          setCardContent(S.card, c.content, false);
          setState(S, c);
          renderCard(S);
        }
      } catch (e) {
        bad ??= e;
      }
    attach(); // pick up sessions still running on the server (in-flight replies, background agents)
    loadSessions();
    const f = cards.find(S => S.cid === all.focus || S.sid === all.focus);
    if (f) focus(f);
    const last = f ?? cards.at(-1);
    if (phone.matches && last && onCanvas(last.card)) centerOn(last.card, false);
    else if (!all.view) fit(false);
    for (const S of cards) told.set(S, settingsOf(S));
    if (bad) throw bad;
  },
);
persist('focus', () => cur?.cid ?? undefined);

/* ---------- a card also open in its own tab (alone.ts): what's done to it in one is done in the other ---------- */
const settingsOf = ({ title, backend, mode, model, effort, fallback, guestFallback }: Session): CardSettings => ({
  title,
  backend,
  mode,
  model,
  effort,
  fallback,
  guestFallback,
});
const told = new WeakMap<Session, CardSettings>(); // the settings the other tab has, as far as this one knows
onSave(() => {
  for (const S of cards) {
    const before = told.get(S),
      now = settingsOf(S);
    told.set(S, now);
    if (!before) continue;
    // only what changed: the rest may have changed there since
    const changes = Object.entries(now).filter(([key, value]) => value !== before[key as keyof CardSettings]);
    if (changes.length) tellOtherTab({ cid: S.cid, backend: S.backend, settings: Object.fromEntries(changes) });
  }
});
onCardNews(news => {
  const S = cards.find(card => card.cid === news.cid);
  if (!S || !(only || saving())) return; // a second canvas tab isn't up to date anyway
  if ('ended' in news) return void (news.ended === 'closed' ? closeSession(S) : clearSession(S, true));
  const { backend, settings } = news,
    { title, mode, model, effort } = settings;
  if (backend !== S.backend) {
    // picked before the first message; later it's the canvas moving the conversation on at a usage limit, which a tab
    // follows by reloading (live.ts), and until then these aren't settings for its agent
    if (S.sid || S.pending) return;
    selectBackend(S, backend, model ?? '');
  }
  if (title !== undefined) setTitle(S.card, title);
  if (mode) setMode(S, mode, false); // (that tab has told the agent)
  if (model !== undefined) setModel(S, model);
  if (effort !== undefined) setEffort(S, effort);
  if ('fallback' in settings) S.fallback = settings.fallback;
  if ('guestFallback' in settings) S.guestFallback = settings.guestFallback;
  told.set(S, settingsOf(S));
  refreshFallbackPicker(S);
  renderCard(S);
  saveSoon();
});

/** How its turn ended, if you haven't looked yet, and since when: a reload keeps both. */
function setState(S: Session, saved: SavedCard) {
  S.news ??= Object.values(TurnEnd).find(end => end === saved.state); // (or its turn ended while the transcript loaded)
  S.savedState = saved.state;
  if (saved.at) S.card.dataset.at = String(saved.at);
  if (S.gen || S.gone) endedWhileClosed(S); // the stream was quicker than the transcript
}
function setRouting(S: Session, routing: Routing) {
  Object.assign(S, {
    fallback: routing.fallback,
    guestFallback: routing.guestFallback,
    segments: routing.segments,
    standbyUntil: routing.standbyUntil,
    limitedUntil: routing.limitedUntil,
    switching: routing.switching,
    shared: routing.shared,
    host: routing.host,
    handoff: routing.handoff,
    handedOff: routing.handedOff,
    offline: routing.offline,
  });
  refreshFallbackPicker(S);
}
// a deleted selection closes cards without the × button's own confirm (its delete confirm covers them), and says what that means
removable(
  'session',
  el => {
    const S = cards.find(s => s.card === el);
    if (S) closeSession(S);
  },
  'Sessions are closed, stopping any that are working; their conversations stay in History.',
);

const STATUS: Record<string, string> = { asking: 'Needs you', busy: 'Working', done: 'Done', failed: 'Failed' };
// drop a card on another card's message box: that conversation goes along as context (its recent part, as text)
referable('session', {
  icon: '◆',
  label: el => cards.find(s => s.card === el)?.title ?? 'session',
  status: el => STATUS[el.dataset.state ?? ''],
  content: (el, label) => {
    const S = cards.find(s => s.card === el);
    const lines = [...(S?.log.children ?? [])].flatMap(r => {
      if (r.matches('.me')) return [`User: ${r.textContent?.trim()}`];
      if (r.matches('.md')) return [`${who(S!.backend)}: ${r.textContent?.trim()}`];
      if (r.matches('.handoff'))
        return [
          `(${r.querySelector('summary b')?.textContent} from ${r.querySelector('summary .arg')?.textContent}:)\n${reportOf(r) ?? ''}`,
        ];
      if (r.matches('details.tool'))
        return [
          `(${who(S!.backend)} used ${r.querySelector('summary b')?.textContent ?? 'a tool'} ${r.querySelector('summary .arg')?.textContent ?? ''})`.replace(
            / \)$/,
            ')',
          ),
        ];
      return [];
    });
    let text = lines.join('\n\n');
    if (text.length > 30_000) text = `…(earlier part left out)\n\n${text.slice(-30_000)}`; // ponytail: the recent end is what matters most
    return {
      text: `Another ${S ? who(S.backend) : 'agent'} session on my canvas, "${label}"${S?.sid ? ` (session ${S.sid})` : ''}:\n\n${text || '(nothing yet)'}`,
    };
  },
});
// arrows to canvas items a card's Claude made or edited: after the cards and the items are back
// ones whose card or item isn't there on this load are kept and written back (tried again next load), not erased
type ItemLink = { cid: string; id: string; acts: ('made' | 'edit')[] };
let unplaced: ItemLink[] = [];
persist(
  'itemLinks',
  () => [...itemLinks(), ...unplaced],
  (list: ItemLink[]) => {
    const ids = byIds();
    unplaced = [];
    each(list, l => {
      const S = cards.find(s => s.cid === l.cid),
        el = ids.get(l.id);
      if (S && el) l.acts.forEach(a => link(S, el, a));
      else unplaced.push(l);
    });
  },
  2,
);
