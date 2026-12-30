// A browser tab showing one window of the canvas, filling it ("Open in its own tab"): /?only=<item id>&card=<card id>.
// It's a second view beside the canvas tab, not a rival for it: it never saves the layout (lib/tabs.ts), and everything
// that needs the rest of the canvas is off in it. What it shows and how edits reach the canvas is canvas/core/onlywindow.ts.
const query = new URLSearchParams(location.search);
/** The id of the one window this tab shows; '' in a normal tab. */
export const only = query.get('only') ?? '';
/** The card that window belongs to (or is), if any: its conversation is loaded and streamed too. */
export const onlyCard = query.get('card') ?? '';
if (only) document.body.classList.add('only'); // before anything is drawn: the canvas and its islands never flash up
