// What you do with a pull request or issue: the footer pinned to the window's bottom (Send to Claude; a pull
// request's merge or mark ready) and the ⋯ menu in the header (check out, open on GitHub, copy the link, close...).

import { type MenuItem, menuSection, openMenu } from '../../canvas/core/menu';
import { button, confirmBox, ICON, make, toast } from '../../lib/dom';
import { MergeMethod, StateAction } from '../../types/github';
import { ghPost, type Pr, publish, REVIEW, sendLabel, sendToClaude, tallyChecks, type What } from './gh';
import { isHttps, showView } from './github';

const MENU = 'GitHub';
let rows: MenuItem[] = [];
// ponytail: one shared section whose rows are swapped before each open, since sections are registered once and
// only one of these menus is ever open
menuSection(MENU, () => rows, true);
/** Open a menu of `items` under the button that asked for it. */
function popup(at: HTMLElement, items: MenuItem[]) {
  rows = items;
  const box = at.getBoundingClientRect();
  openMenu([], box.left, box.bottom + 4, [MENU], at);
}

/** A pinned footer: `left`, then `right` pushed to the far edge. */
export function footer(left: HTMLElement, ...right: HTMLElement[]) {
  const foot = make('div', 'ghfoot');
  foot.append(left, make('span', 'spacer'), ...right);
  return foot;
}

/** A borderless Send to Claude button: one choice is sent at once, more open a menu to pick from. */
export function sendButton(choices: MenuItem[]) {
  const sendButton = button(`${sendLabel()}${choices.length > 1 ? ' ▾' : ''}`, 'ghquiet', () =>
    choices.length > 1 ? popup(sendButton, choices) : choices[0].run(),
  );
  return sendButton;
}

/** The ⋯ button: what you do less often. `items` is asked each time it opens, so it reads the current state. */
export function moreButton(items: () => MenuItem[]) {
  const menuButton = button('⋯', 'ghquiet ghmore-b', () => popup(menuButton, items()));
  menuButton.setAttribute('aria-label', 'More actions');
  return menuButton;
}

/** Open on GitHub and Copy link, when the address is https. */
export const linkItems = (url: string): MenuItem[] =>
  isHttps(url)
    ? [
        { label: 'Open on GitHub', run: () => open(url, '_blank', 'noopener') },
        { label: 'Copy link', run: () => copyLink(url) },
      ]
    : [];

const METHODS: Record<MergeMethod, string> = {
  [MergeMethod.Squash]: 'Squash and merge',
  [MergeMethod.Merge]: 'Create a merge commit',
  [MergeMethod.Rebase]: 'Rebase and merge',
};
let method = MergeMethod.Squash; // the last one picked, for the next pull request too

/** The footer: Send to Claude, then the review state and the merge (or mark ready) button. */
export function prFooter(pr: Pr) {
  const right =
    pr.state !== 'OPEN'
      ? []
      : [
          ...(REVIEW[pr.review] ? [make('span', 'ghreview', REVIEW[pr.review])] : []),
          pr.draft ? readyButton(pr) : mergeButton(pr),
        ];
  return footer(sendButton(sendChoices(pr)), ...right);
}

/** The pull request, and its failing checks and review comments when it has any. */
function sendChoices(pr: Pr): MenuItem[] {
  const failing = tallyChecks(pr.checks).fail,
    // a review with no words (a bare approval) gives Claude nothing to act on
    notes = pr.reviews.filter(review => review.body.trim()).length + pr.inline.length + pr.comments.length;
  const send = (what: What) => () => sendToClaude(what, pr.number, pr.title);
  return [
    { label: 'This pull request', run: send('pr') },
    ...(failing ? [{ label: `Failing checks (${failing})`, run: send('checks') }] : []),
    ...(notes ? [{ label: `Review comments (${notes})`, run: send('reviews') }] : []),
  ];
}

/** The merge button and, joined to it, the ▾ that picks how it merges. */
function mergeButton(pr: Pr) {
  const number = pr.number,
    split = make('span', 'ghsplit');
  const label = () => METHODS[method];
  const go = button(label(), 'primary', async () => {
    const done = await publish(
      'Merge this pull request?',
      `${label()}: pull request #${number} "${pr.title}", ${pr.head} into ${pr.base}.`,
      'Merge',
      { n: number, op: 'merge', method },
      `Merged #${number}.`,
    );
    if (done) showView();
  });
  const pick = button('▾', 'primary', () =>
    popup(
      pick,
      (Object.entries(METHODS) as [MergeMethod, string][]).map(([key, text]) => ({
        label: text,
        icon: key === method ? ICON.check : undefined,
        run: () => {
          method = key;
          go.textContent = label();
        },
      })),
    ),
  );
  pick.setAttribute('aria-label', 'Merge method');
  if (pr.mergeable === 'CONFLICTING') {
    go.disabled = pick.disabled = true;
    go.title = 'This branch has conflicts with the base branch';
  }
  split.append(go, pick);
  return split;
}

/** Takes a draft out of draft. */
function readyButton(pr: Pr) {
  return button('Ready for review', 'primary', () =>
    stateChange(
      pr,
      StateAction.Ready,
      'Mark ready for review?',
      'Takes {} out of draft and asks for reviews.',
      'Mark ready',
    ),
  );
}

/** Close, reopen or mark ready, after a confirm; `text` has {} where the pull request is named. */
async function stateChange(pr: Pr, action: StateAction, title: string, text: string, word: string) {
  const number = pr.number,
    what = `pull request #${number} "${pr.title}"`;
  const done = {
    close: `Closed #${number}.`,
    reopen: `Reopened #${number}.`,
    ready: `#${number} is ready for review.`,
  }[action];
  if (await publish(title, text.replace('{}', what), word, { n: number, op: 'state', kind: 'pr', action }, done!))
    showView();
}

/** A pull request's ⋯ menu. */
export function prMore(pr: Pr, redraw: () => void) {
  return moreButton(() => [
    { label: 'Check out', run: () => checkout(pr, redraw) },
    ...linkItems(pr.url),
    ...(pr.state === 'OPEN'
      ? [
          {
            label: 'Close pull request',
            run: () =>
              stateChange(pr, StateAction.Close, 'Close this pull request?', 'Closes {} without merging.', 'Close'),
          },
        ]
      : pr.state === 'CLOSED'
        ? [
            {
              label: 'Reopen',
              run: () => stateChange(pr, StateAction.Reopen, 'Reopen this pull request?', 'Reopens {}.', 'Reopen'),
            },
          ]
        : []),
  ]);
}

/** Copy an address. */
function copyLink(url: string) {
  navigator.clipboard?.writeText(url).then(
    () => toast('Link copied.'),
    () => toast('Copy failed (the browser blocked the clipboard).'),
  ) ?? toast('Copy failed (the browser blocked the clipboard).');
}

/** Check out, then `redraw` the pull request: HEAD is now its newest commit, so its files open from disk. */
async function checkout(pr: Pr, redraw: () => void) {
  if (
    !(await confirmBox(
      `Check out #${pr.number}?`,
      `Switches this folder to the branch ${pr.head} (gh pr checkout). Uncommitted changes that conflict will stop it.`,
      'Check out',
    ))
  )
    return;
  const result = await ghPost({ op: 'checkout', n: pr.number });
  if (result.ok) redraw();
  await confirmBox(
    result.ok ? 'Checked out' : 'Checkout failed',
    result.out || (result.ok ? `On ${pr.head} now.` : 'gh gave no reason.'),
    'OK',
  );
}
