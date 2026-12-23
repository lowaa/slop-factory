import { storybookTest } from "@storybook/addon-vitest/vitest-plugin";
import { playwright } from "@vitest/browser-playwright";
import { defineConfig } from "vitest/config";

export default defineConfig({
  plugins: [storybookTest({ configDir: ".storybook" })],
  optimizeDeps: {
    // The addon's injected setup lives outside the dependency scan.
    include: ["aria-query", "lz-string", "pretty-format"],
    // Vite keys its cache on the lockfile and config, not on what the source
    // imports. A cache from before a story's new import makes Vite find the
    // dependency mid-run and reload the page under the tests, so scan afresh.
    force: true,
  },
  test: {
    name: "shell stories",
    browser: {
      provider: playwright({ contextOptions: { hasTouch: true } }),
      enabled: true,
      headless: true,
      instances: [{ browser: "chromium" }],
    },
  },
});
