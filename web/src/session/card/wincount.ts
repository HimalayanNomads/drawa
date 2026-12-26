// The count on a card's tab: one button holding its windows and its sub-agents (finished ones included), each with
// the toolbar's icon for it, and a pulsing dot by the agents while one still runs. It opens the card's own menu: the
// windows inside the card (picking one shows it in place of the chat), its agents with their state (picking one opens
// its window there too), the Windows & Agents pane and, last, the card's Card Content choice (also on its
// right-click menu): whether what it makes from now on opens inside it or on the canvas. It never shrinks away as
// the tab's model text does, so it shows on a collapsed card too.
import { cardContentRows } from '../../canvas/core/cardcontent';
import { type MenuItem, menuSection, openMenu } from '../../canvas/core/menu';
import { refIcon } from '../../canvas/core/refs';
import { titleOf } from '../../canvas/core/window';
import {
  agentIn,
  agentsOf,
  inside,
  knownCards,
  onWindowsChange,
  pullIn,
  reveal,
  running,
  showTab,
  tabsOf,
  windowsOf,
} from '../../canvas/core/windows';
import { LUCIDE, make } from '../../lib/dom';
import { agentIcon, openWindowsPane } from '../../panels/windowspane';
import type { AgentReport } from '../../types/windows';

const counts = new WeakMap<HTMLElement, HTMLElement>(); // card -> its count
const IN_CARD = 'Inside this card',
  AGENTS = 'Agents',
  CARD_CONTENT = 'Card content';
/** Past this many windows inside the card, the menu lists the first ones and points to the pane for the rest. */
const MAX_ROWS = 8;

/** The count for a card's tab (session.ts puts it after the title). */
export function windowCount(card: HTMLElement) {
  const count = make('button', 'wcount');
  count.type = 'button';
  count.hidden = true;
  count.setAttribute('aria-haspopup', 'menu');
  count.onclick = event => {
    event.stopPropagation();
    const at = count.getBoundingClientRect();
    openMenu([card], at.left, at.bottom + 4, [IN_CARD, AGENTS, CARD_CONTENT], count);
  };
  counts.set(card, count);
  return count;
}

/** A count with its icon, as `[icon] 5`. */
function countWith(icon: string, value: number, cls: string) {
  const part = make('span', cls);
  part.innerHTML = icon;
  part.append(String(value));
  return part;
}

const plural = (value: number, noun: string) => `${value} ${noun}${value === 1 ? '' : 's'}`;

function paint(card: HTMLElement) {
  const count = counts.get(card);
  if (!count) return;
  const windows = windowsOf(card).filter(el => !agentIn(el)).length,
    agents = agentsOf(card),
    working = agents.filter(running).length;
  count.hidden = !windows && !agents.length;
  const parts: HTMLElement[] = [];
  if (windows) parts.push(countWith(LUCIDE.windows, windows, 'wn'));
  if (agents.length) {
    const agentCount = countWith(LUCIDE.bot, agents.length, 'wa');
    if (working) agentCount.append(make('span', 'live')); // the one accent on the tab: something is still running
    parts.push(agentCount);
  }
  count.replaceChildren(...parts, make('span', 'caret'));
  const said = [
    windows && plural(windows, 'window'),
    agents.length && `${plural(agents.length, 'agent')}${working ? `, ${working} running` : ''}`,
  ].filter(Boolean);
  count.setAttribute('aria-label', said.join(', '));
  count.title = `${said.join(', ')}. Show what's inside the card`;
}
onWindowsChange(() => knownCards().forEach(paint));

/** An agent's window, shown inside its card (brought back first if it left the page, pulled in if it's outside). */
function openInCard(card: HTMLElement, agent: AgentReport) {
  if (!agent.window.isConnected || !inside(agent.window)) {
    agent.open(false); // reveal below is the one view move
    pullIn(agent.window, true);
  }
  reveal(agent.window);
  showTab(card, agent.window);
}

menuSection(
  IN_CARD,
  ([card]) => {
    const tabs = tabsOf(card).filter(el => !agentIn(el)),
      rows: MenuItem[] = tabs
        .slice(0, MAX_ROWS)
        .map(el => ({ label: titleOf(el) || 'Untitled', icon: refIcon(el.dataset.kind ?? ''), run: () => reveal(el) }));
    if (tabs.length > MAX_ROWS)
      rows.push({ label: `All ${tabs.length} in the pane…`, run: () => openWindowsPane(card) });
    return rows;
  },
  true,
);
menuSection(
  AGENTS,
  ([card]) => [
    ...agentsOf(card).map(agent => ({
      label: titleOf(agent.window) || 'Agent',
      icon: agentIcon(agent.state),
      note: agent.state,
      run: () => openInCard(card, agent),
    })),
    // always there, so the menu reaches the pane even with no agents
    { label: 'Windows & Agents pane', icon: LUCIDE.windows, keys: 'Alt+W', run: () => openWindowsPane(card) },
  ],
  true,
);
// on the card's right-click menu too: there before it has made anything (its count shows only once it has)
menuSection(CARD_CONTENT, els =>
  els.length === 1 && els[0].dataset.kind === 'session' ? cardContentRows(els[0]) : [],
);
