// The count on a card's tab: "▣ 4 ▾", its windows, with "⧉ 1" pulsing beside it while sub-agents run (finished ones
// are counted in its tooltip and the Windows & Agents pane only). It opens the card's own menu: the windows inside
// the card (picking one shows it in place of the chat), its agents with their state (picking one opens its window
// there too) and, last, the Windows & Agents pane. It never shrinks away as the tab's model text does, so it shows on a
// collapsed card too.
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
import { make } from '../../lib/dom';
import { openWindowsPane } from '../../panels/windowspane';
import { type AgentReport, AgentState } from '../../types/windows';

const counts = new WeakMap<HTMLElement, HTMLElement>(); // card -> its count
const IN_CARD = 'Inside this card',
  AGENTS = 'Agents';
/** Past this many windows inside the card, the menu lists the first ones and points to the pane for the rest. */
const MAX_ROWS = 8;
const STATE_GLYPH: Record<AgentState, string> = {
  [AgentState.Running]: '●',
  [AgentState.Background]: '●',
  [AgentState.Done]: '✓',
  [AgentState.Failed]: '✕',
};

/** The count for a card's tab (session.ts puts it after the title). */
export function windowCount(card: HTMLElement) {
  const count = make('button', 'wcount');
  count.type = 'button';
  count.hidden = true;
  count.setAttribute('aria-haspopup', 'menu');
  count.onclick = event => {
    event.stopPropagation();
    const at = count.getBoundingClientRect();
    openMenu([card], at.left, at.bottom + 4, [IN_CARD, AGENTS]);
  };
  counts.set(card, count);
  return count;
}

function paint(card: HTMLElement) {
  const count = counts.get(card);
  if (!count) return;
  const windows = windowsOf(card).filter(el => !agentIn(el)).length,
    agents = agentsOf(card),
    working = agents.filter(running).length;
  count.hidden = !windows && !agents.length;
  const parts: HTMLElement[] = [];
  if (windows || !working) parts.push(make('span', 'wn', windows ? `▣ ${windows}` : '⧉'));
  if (working) parts.push(make('span', 'wa', `⧉ ${working}`));
  count.replaceChildren(...parts, make('span', 'caret'));
  const said = [
    windows && `${windows} window${windows === 1 ? '' : 's'}`,
    agents.length &&
      `${agents.length} sub-agent${agents.length === 1 ? '' : 's'}${working ? `, ${working} running` : ''}`,
  ].filter(Boolean);
  count.title = `${said.join(', ')}. Show what's inside the card`;
  count.setAttribute('aria-label', count.title);
}
onWindowsChange(() => knownCards().forEach(paint));

/** An agent's window, shown inside its card (brought back first if it left the page, pulled in if it's outside). */
function openInCard(card: HTMLElement, agent: AgentReport) {
  if (!agent.window.isConnected || !inside(agent.window)) {
    agent.open();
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
      label: `${titleOf(agent.window) || 'Agent'} · ${agent.state}`,
      icon: STATE_GLYPH[agent.state],
      run: () => openInCard(card, agent),
    })),
    // always there, so the menu reaches the pane even with no agents
    { label: 'Windows & Agents pane', keys: 'Alt+W', run: () => openWindowsPane(card) },
  ],
  true,
);
