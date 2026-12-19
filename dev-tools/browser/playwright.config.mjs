import { defineConfig } from "playwright/test";
import { contextOptionsFor } from "./lib.mjs";

export default defineConfig({
  testDir: ".",
  testMatch: /.*\.spec\.mjs/,
  fullyParallel: true,
  reporter: "line",
  use: { headless: true },
  projects: [
    { name: "desktop", use: contextOptionsFor("desktop") },
    { name: "mobile", use: contextOptionsFor("mobile") },
  ],
});
