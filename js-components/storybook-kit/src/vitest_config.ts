import { storybookTest } from "@storybook/addon-vitest/vitest-plugin";
import react from "@vitejs/plugin-react";
import { playwright, type PlaywrightProviderOptions } from "@vitest/browser-playwright";
import { defineConfig } from "vitest/config";

// addon-vitest's injected setup file lives inside node_modules rather than
// project source, so Vite's dependency-optimizer scanner (which only crawls
// from source entry points) never discovers its CJS-only transitive deps to
// pre-bundle/ESM-interop them, and they fail to load in the browser with
// "does not provide an export named ...". Hand-listing them here is the
// workaround; a future dependency bump may surface a new one the same way.
const ADDON_OPTIMIZE_DEPS = ["aria-query", "lz-string", "pretty-format"];

export interface StorybookVitestConfigOptions {
  /** Vitest project name shown in the story test output. */
  name?: string;
  /** Storybook config directory, relative to the package root. */
  configDir?: string;
  /** Extra dependencies to pre-bundle alongside the addon's. */
  optimizeDepsInclude?: readonly string[];
  /** Options passed to playwright(), such as contextOptions. */
  playwright?: PlaywrightProviderOptions;
}

// Separate from a package's vitest.config.ts (jsdom + RTL component tests):
// addon-vitest needs a real browser environment to run *.stories.tsx files
// (play functions and addon-a11y checks included) via `npm run test:storybook`.
export function storybookVitestConfig(options: StorybookVitestConfigOptions = {}) {
  const {
    name = "storybook",
    configDir = ".storybook",
    optimizeDepsInclude = [],
    playwright: playwrightOptions,
  } = options;

  return defineConfig({
    plugins: [storybookTest({ configDir })],
    optimizeDeps: {
      include: [...ADDON_OPTIMIZE_DEPS, ...optimizeDepsInclude],
      // Vite keys its cache on the lockfile and config, not on what the source
      // imports. A cache from before a story's new import makes Vite find the
      // dependency mid-run and reload the page under the tests, so scan afresh.
      force: true,
    },
    test: {
      name,
      api: {
        // Browser mode still needs an API server. Port 0 asks the OS for a free
        // one per run, instead of sharing the fixed default port across runs.
        port: 0,
      },
      browser: {
        enabled: true,
        headless: true,
        provider: playwright(playwrightOptions),
        instances: [{ browser: "chromium" }],
      },
    },
  });
}

export interface JsdomVitestConfigOptions {
  /** Setup files run before every test file, in order. */
  setupFiles?: string[];
}

export function jsdomVitestConfig(options: JsdomVitestConfigOptions = {}) {
  return defineConfig({
    plugins: [react()],
    test: {
      environment: "jsdom",
      setupFiles: options.setupFiles ?? ["./src/test/setup.ts"],
      // Components import their own .scss; compiling it adds nothing to a
      // jsdom assertion and would make sass a hard test dependency.
      css: false,
    },
  });
}
