// The actions every canvas item can go through (lib/actions.ts): moved and resized (canvas/core/itemactions.ts),
// renamed, collapsed and removed (canvas/core/window.ts). Items are named by their data-id.

/** The kinds of item action. The values are what the action log holds: don't change them. */
export enum ItemActionType {
  Move = 'items.move',
  Resize = 'item.resize',
  Rename = 'item.rename',
  Collapse = 'item.collapse',
  Remove = 'item.remove',
  Restore = 'item.restore',
  PullIn = 'item.pull-in',
  PopOut = 'item.pop-out',
}

/** One item's move, in canvas units. */
export type Move = {
  id: string;
  from: [number, number];
  to: [number, number];
};

/** Items moved together: a drag, a nudge, a selection moved. */
export type ItemsMove = {
  type: ItemActionType.Move;
  moves: Move[];
};

/** An item's position and size as its inline styles say them, a floating window's screen spot (--fx, --fy)
 *  included: strings, so undo puts back exactly what was there (`rect()` gives numbers). */
export type PositionAndSizeStyles = Record<'left' | 'top' | 'width' | 'height' | '--fx' | '--fy', string>;

/** An item resized (from a left or top edge it moves too). */
export type ItemResize = {
  type: ItemActionType.Resize;
  id: string;
  from: PositionAndSizeStyles;
  to: PositionAndSizeStyles;
};

/** A window renamed. */
export type ItemRename = {
  type: ItemActionType.Rename;
  id: string;
  from: string;
  to: string;
};

/** A window collapsed to its tab (`min`), or opened again. */
export type ItemCollapse = {
  type: ItemActionType.Collapse;
  id: string;
  min: boolean;
};

/** A window taken off the canvas, or put back while its Undo toast still holds it. */
export type ItemRemove = {
  type: ItemActionType.Remove | ItemActionType.Restore;
  id: string;
};

/** Windows pulled into their card as tabs, or popped out of it onto the canvas (canvas/core/windows.ts). */
export type WindowsHomeMove = {
  type: ItemActionType.PullIn | ItemActionType.PopOut;
  ids: string[];
  /** each window's canvas spot, in the order of `ids`: pulling in, where it was; popping out, where it went */
  spots: [number, number][];
  /** the window whose tab the card shows while they're inside, if one of these */
  shown?: string;
};
