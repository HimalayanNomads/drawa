/** How a pull request merges; the values are what the server's `merge` op takes. */
export enum MergeMethod {
  Squash = 'squash',
  Merge = 'merge',
  Rebase = 'rebase',
}

/** A pull request's or issue's state changes (an issue can't be Ready); the values are what the server's `state` op
 *  takes. */
export enum StateAction {
  Close = 'close',
  Reopen = 'reopen',
  Ready = 'ready',
}
