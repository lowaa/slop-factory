import { defineConfig } from "vitest/config";

export default defineConfig({
  test: {
    include: ["src/test/*.browser.ts"],
    // Each has a server and a browser of its own, which a small CI machine
    // can't run side by side in the time that a test has.
    fileParallelism: false,
  },
});
