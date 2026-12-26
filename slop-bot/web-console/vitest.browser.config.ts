import { defineConfig } from "vitest/config";

export default defineConfig({
  test: {
    include: ["src/test/*.browser.ts"],
    // Each has a server and a browser of its own, which a small CI machine
    // can't run side by side. Starting those counts towards a test's time.
    fileParallelism: false,
    testTimeout: 30_000,
  },
});
