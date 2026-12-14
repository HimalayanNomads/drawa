// The guided tour's steps: lib/tourSteps.ts says what they are, lib/tour.ts shows them.
export interface TourStep {
  // CSS selectors tried in turn: the first one on screen is ringed. None (or none on screen, as on a phone where a
  // button is hidden): the step sits in the middle of the page
  targets: string[];
  title: string;
  text: string; // plain text; keys in backticks show as key caps: "`Ctrl+K` finds anything"
}
