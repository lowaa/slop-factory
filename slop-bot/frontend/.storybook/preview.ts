import { assertNoDefaultStyledControls, rootAttributeTheme } from "@slop-factory/storybook-kit/default_style_check";
import type { Preview } from "@storybook/react-vite";
import "../src/index.scss";

export default {
  parameters: { layout: "fullscreen", a11y: { test: "error" } },
  afterEach({ canvasElement }) {
    assertNoDefaultStyledControls(canvasElement, undefined, {
      themes: ["light", "dark"].map(name => rootAttributeTheme(name, "data-theme", name)),
    });
  },
} satisfies Preview;
