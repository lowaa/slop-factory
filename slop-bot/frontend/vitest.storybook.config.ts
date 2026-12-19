import { storybookTest } from "@storybook/addon-vitest/vitest-plugin";
import { playwright } from "@vitest/browser-playwright";
import { defineConfig } from "vitest/config";

export default defineConfig({
  plugins: [storybookTest({ configDir: ".storybook" })],
  // The addon's injected setup lives outside the dependency scan.
  optimizeDeps: { include: ["aria-query", "lz-string", "pretty-format"] },
  test: {
    name: "shell stories",
    browser: {
      provider: playwright({ contextOptions: { hasTouch: true } }),
      enabled: true,
      headless: true,
      instances: [
        { name: "desktop", browser: "chromium", viewport: { width: 1280, height: 800 } },
        { name: "mobile", browser: "chromium", viewport: { width: 375, height: 740 } },
      ],
    },
  },
});
