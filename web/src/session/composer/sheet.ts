// A phone's session settings: the row under the message box (agent, model, effort, fallback, context, usage) doesn't fit
// one there, so its place is taken by a ⋮ button in the message bar, which opens the same controls as a sheet from the
// bottom of the screen, each with its name. They're moved in while it's open, not copied: one of each, one state.
import { track } from '../../canvas/core/drag';
import { button, ICON, iconButton, make, reducedMotion } from '../../lib/dom';

/** The ⋮ button that opens `controls` (which live in `dock`) as a sheet. Shown on phones only (session.css). */
export function settingsButton(dock: HTMLElement, controls: HTMLElement) {
  const open = iconButton(ICON.windowMenu, 'Session settings', () => openSheet(dock, controls), 'more');
  open.type = 'button';
  open.setAttribute('aria-haspopup', 'dialog');
  return open;
}

function openSheet(dock: HTMLElement, controls: HTMLElement) {
  const sheet = make('dialog', 'sheet'),
    head = make('header', 'sheet-h'),
    title = make('h2', '', 'Session settings'),
    before = controls.nextSibling;
  title.id = 'sheet-title';
  sheet.setAttribute('aria-labelledby', title.id);
  /** Slide it out, then close. */
  const close = async () => {
    if (!reducedMotion()) {
      const leave = { duration: 160, easing: 'ease-in', fill: 'forwards' } as const;
      sheet.animate({ opacity: 0 }, { ...leave, pseudoElement: '::backdrop' });
      await sheet.animate({ transform: 'translateY(100%)' }, leave).finished;
    }
    sheet.close();
  };
  // the agent asks for something while the sheet covers it: said here (session.css shows it), and a tap goes to it
  const asking = button('Approval needed', 'asking', async () => {
    await close();
    dock.closest('.card')?.querySelector('.ask:not(.done)')?.scrollIntoView({ block: 'nearest' });
  });
  const news = make('span', 'news');
  news.setAttribute('role', 'status');
  news.append(asking);
  head.append(title, news, iconButton(ICON.x, 'Close', close));
  sheet.append(head, controls);
  dock.append(sheet);
  // a tap that puts away an open list isn't one that closes the sheet too; noted before the list's own listener runs
  let listOpen = false;
  const noteList = () => {
    listOpen = !!sheet.querySelector('.xsel-menu');
  };
  addEventListener('pointerdown', noteList, true);
  sheet.onclose = () => {
    removeEventListener('pointerdown', noteList, true);
    dock.insertBefore(controls, before);
    sheet.remove();
  };
  sheet.oncancel = event => {
    event.preventDefault(); // Esc, or Android's Back
    void close();
  };
  // a tap on the dimmed page above it (the dialog's own box is all sheet)
  sheet.onclick = event => {
    if (!listOpen && event.target === sheet && event.clientY < sheet.getBoundingClientRect().top) void close();
  };
  // pull it down by its top to put it away
  head.onpointerdown = event => {
    if ((event.target as Element).closest('button')) return;
    track(
      head,
      event,
      (_, down) => (sheet.style.transform = `translateY(${Math.max(0, down)}px)`),
      () => {
        const far = new DOMMatrix(getComputedStyle(sheet).transform).m42 > 70;
        if (far) void close();
        else sheet.style.transform = '';
      },
    );
  };
  // it's in the card's part of the page, but over it: the card and the canvas don't get its presses and keys
  for (const event of ['pointerdown', 'keydown', 'wheel']) sheet.addEventListener(event, e => e.stopPropagation());
  sheet.showModal();
}
