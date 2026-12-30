// What the guided tour (lib/tour.ts) shows, in order: the parts of the page a new user meets first, each with what
// it's for and the key that reaches it. The tour runs on desktops only (lib/tour.ts), so steps can point at desktop
// controls; a step whose part isn't on screen still shows, in the middle of the page.
import type { TourStep } from '../types/tour';

export const TOUR_STEPS: TourStep[] = [
  {
    targets: [],
    title: 'Welcome to Drawa',
    text: 'A canvas around your coding agents. Each session is a card, and what it reads, edits and runs opens in windows beside it. Step through with `→` and `←`; `Esc` ends the tour.',
  },
  {
    targets: ['.card.focus', '.card'],
    title: 'A session',
    text: 'Write to the agent in the box at the bottom of the card and send it. Its replies stream in here, and its questions and approvals wait for you in the card.',
  },
  // the pickers are selects that enhance() (lib/select.ts) hides behind a button right after each
  {
    targets: ['.card.focus .modelsel + .xsel', '.card .modelsel + .xsel'],
    title: 'Choose a model',
    text: 'Pick the model this session runs on. Your choice becomes the default for new sessions with the same agent.',
  },
  {
    targets: ['.card.focus .effortsel + .xsel', '.card .effortsel + .xsel'],
    title: 'Set the effort',
    text: 'How hard the agent thinks: lower answers faster, higher takes longer on hard problems. A change applies from your next message, and new sessions start with it too.',
  },
  {
    targets: ['#btn-new'],
    title: 'New session',
    text: '`N` starts another agent, and `C` moves between your sessions.',
  },
  {
    targets: ['#modes'],
    title: 'Moving around',
    text: 'Drag on empty canvas to select windows, or switch to Hand (`H`) to pan. Hold `Space` and drag to pan any time; `Ctrl`+scroll zooms.',
  },
  {
    targets: ['#btn-draw'],
    title: 'Draw',
    text: '`D` lets you sketch on the canvas: pens, shapes, text, and arrows between windows. `Esc` stops drawing.',
  },
  {
    targets: ['#btn-scratch'],
    title: 'Scratchpads and terminals',
    text: 'A scratchpad (`S`) is a Markdown window for notes, code, diagrams and callouts. The button beside it opens a shell in a window.',
  },
  {
    targets: ['#btn-find'],
    title: 'Find anything',
    text: '`Ctrl+K` finds windows, project files and code symbols, and runs any action by name.',
  },
  {
    targets: ['#btn-git'],
    title: 'Git',
    text: '`G` opens your changes: read the diffs, commit (the agent can draft the message) and push.',
  },
  {
    targets: ['#btn-windows'],
    title: 'Sessions',
    text: 'Every session in one list, the ones that need you first. Jump to one, or put it away with its windows.',
  },
  {
    targets: ['#nav'],
    title: 'Map and zoom',
    text: 'The minimap shows where everything is: click it to go there. `F` fits everything in view.',
  },
  {
    targets: ['#btn-menu'],
    title: 'The menu',
    text: 'Past sessions to reopen (History), Files, Settings, and every shortcut (`?`). Take this tour again any time from Settings › Help.',
  },
];
