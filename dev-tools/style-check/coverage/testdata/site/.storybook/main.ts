import type { StorybookConfig } from "@storybook/react-vite";

const config: StorybookConfig = {
  stories: ["../src/*.stories.tsx"],
  core: { disableTelemetry: true },
  framework: { name: "@storybook/react-vite", options: {} },
};

export default config;
