import { defineConfig } from "vitest/config";

export default defineConfig({
  test: {
    environment: "jsdom",
    include: ["src/**/*.test.ts"],
    // markdown.ts imports its stylesheet; compiling it adds nothing to a
    // jsdom assertion.
    css: false,
  },
});
