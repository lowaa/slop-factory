import type { StorybookConfig } from "@storybook/react-vite";

export default {
  framework: "@storybook/react-vite",
  core: { disableTelemetry: true },
  addons: ["@storybook/addon-vitest", "@storybook/addon-a11y"],
  stories: ["../src/**/*.stories.tsx"],
} satisfies StorybookConfig;
