// Runs before every jsdom test file via each package's src/test/setup.ts.
// oxlint-disable-next-line import/no-unassigned-import -- registers jest-dom matchers on expect
import "@testing-library/jest-dom/vitest";
import { cleanup } from "@testing-library/react";
import { afterEach } from "vitest";

// testing-library only auto-cleans under Jest's global afterEach; vitest
// needs it explicitly or DOM from one test leaks into the next.
afterEach(() => {
  cleanup();
});
