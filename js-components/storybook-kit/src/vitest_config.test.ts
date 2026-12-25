import { describe, expect, it } from "vitest";
import { jsdomVitestConfig, storybookVitestConfig } from "./vitest_config";

describe("storybookVitestConfig", () => {
  it("defaults to the storybook project with a fresh dependency scan and an ephemeral API port", () => {
    const config = storybookVitestConfig();

    expect(config.plugins).toHaveLength(1);
    expect(config.optimizeDeps).toMatchObject({
      include: ["aria-query", "lz-string", "pretty-format"],
      force: true,
    });
    expect(config.test?.api).toMatchObject({ port: 0 });
    expect(config.test?.name).toBe("storybook");
    expect(config.test?.browser).toMatchObject({
      enabled: true,
      headless: true,
      instances: [{ browser: "chromium" }],
    });
  });

  it("adds package-specific optimizeDeps without dropping the addon's", () => {
    const config = storybookVitestConfig({ name: "shell stories", optimizeDepsInclude: ["react"] });

    expect(config.test?.name).toBe("shell stories");
    expect(config.optimizeDeps?.include).toEqual(["aria-query", "lz-string", "pretty-format", "react"]);
  });
});

describe("jsdomVitestConfig", () => {
  it("defaults to jsdom with the shared DOM setup", () => {
    const config = jsdomVitestConfig();

    expect(config.plugins).toHaveLength(1);
    expect(config.test?.environment).toBe("jsdom");
    expect(config.test?.setupFiles).toEqual(["./src/test/setup.ts"]);
    expect(config.test?.css).toBe(false);
  });

  it("keeps caller setup files in order", () => {
    const config = jsdomVitestConfig({
      setupFiles: ["@slop-factory/storybook-kit/vitest_setup", "./src/test/setup.ts"],
    });

    expect(config.test?.setupFiles).toEqual([
      "@slop-factory/storybook-kit/vitest_setup",
      "./src/test/setup.ts",
    ]);
  });
});
