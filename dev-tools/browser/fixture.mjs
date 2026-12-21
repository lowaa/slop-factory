import { test as base, expect } from "playwright/test";
import { openBrowser } from "./lib.mjs";

// Adds worker-scoped `browser` (overriding Playwright's own Chromium launch)
// and `backend` ("cdp" or "playwright") so tests get CDP-first behaviour
// without changing how they use `page`.
export const test = base.extend({
  browserSession: [
    async ({}, use) => {
      const opened = await openBrowser();
      await use(opened);
      await opened.browser.close();
    },
    { scope: "worker" },
  ],
  browser: [
    async ({ browserSession }, use) => {
      await use(browserSession.browser);
    },
    { scope: "worker" },
  ],
  backend: [
    async ({ browserSession }, use) => {
      await use(browserSession.backend);
    },
    { scope: "worker" },
  ],
});

export { expect };
