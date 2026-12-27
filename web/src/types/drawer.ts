// The drawer's panes (panels/drawer.ts): past sessions or the project's files, each opened from the ☰ menu or by its keys.

/** What the drawer shows. The values are the ids of the panes' elements in index.html. */
export enum DrawerPane {
  History = 'history',
  Files = 'files',
}

/** One pane: what the drawer calls it, what opens it and how it fills itself. */
export type DrawerPaneSpec = {
  title: string;
  /** its search box, focused when it opens */
  search: string;
  load: () => Promise<unknown>;
  /** runs before each opening's load */
  opening?: () => void;
};
