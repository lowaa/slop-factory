import { storybookVitestConfig } from "@slop-factory/storybook-kit/vitest_config";

export default storybookVitestConfig({
  name: "shell stories",
  playwright: { contextOptions: { hasTouch: true } },
});
