import path from "node:path";
import { fileURLToPath } from "node:url";
import { defineConfig } from "playwright/test";
import { contextOptionsFor } from "../../dev-tools/browser/lib.mjs";

// Browser tests run against the Vite dev server (started below unless one is
// already listening, e.g. a dev server you have open). Every test mocks
// /v1/** with page.route, so no daemon or mock API is needed.

const here = path.dirname(fileURLToPath(import.meta.url));
const port = Number(process.env.SLOP_WEB_PORT || 5173);
const baseURL = process.env.SLOP_WEB_BASE_URL || `http://127.0.0.1:${port}`;

export default defineConfig({
  testDir: path.join(here, "tests"),
  testMatch: /.*\.spec\.mjs/,
  outputDir: path.join(here, "test-results"),
  fullyParallel: true,
  reporter: "line",
  timeout: 30_000,
  expect: { timeout: 7_000 },
  use: {
    baseURL,
    headless: true,
  },
  webServer: process.env.SLOP_WEB_BASE_URL
    ? undefined
    : {
        command: `npm run dev -- --host 127.0.0.1 --port ${port} --strictPort`,
        cwd: here,
        url: baseURL,
        reuseExistingServer: !process.env.CI,
        timeout: 60_000,
      },
  projects: [
    { name: "desktop", use: contextOptionsFor("desktop") },
    { name: "mobile", use: contextOptionsFor("mobile") },
  ],
});