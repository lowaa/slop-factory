import { storybookVitestConfig } from "@slop-factory/storybook-kit/vitest_config";

export default storybookVitestConfig({
  optimizeDepsInclude: [
    // react is here because the kit's stories import none themselves (the
    // automatic JSX runtime only reaches react/jsx-runtime), so the scanner
    // never finds the default import Storybook's own preview makes.
    "react",
  ],
  // The default-look check's light pass is "no theme set", which is only
  // light when the browser prefers light.
  playwright: { contextOptions: { colorScheme: "light" } },
});
