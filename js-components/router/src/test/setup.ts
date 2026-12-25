// Shared RTL cleanup and jest-dom matchers.
// oxlint-disable-next-line import/no-unassigned-import -- side-effect setup
import "@slop-factory/storybook-kit/vitest_setup";

// The router resets scroll on navigation; jsdom has no layout to scroll and
// logs "Not implemented" for every call.
window.scrollTo = () => {};
