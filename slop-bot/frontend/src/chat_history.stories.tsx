import type { Meta, StoryObj } from "@storybook/react-vite";
import { expect } from "storybook/test";
import { Example } from "./test/example";
import { snapshot } from "./test/fixtures";
import { parameters, phone } from "./test/chat";

export default { title: "Chat/History", parameters } satisfies Meta;

export const History: StoryObj = {
  render: () => <Example path="/?panel=history" dark initial={{ state: "connected", snapshot }} />,
  play: async ({ canvas }) => {
    const link = await canvas.findByRole("link", { name: /Review component/ });
    await expect(link).toHaveAttribute("href", expect.stringContaining("chat=7"));
    await expect(canvas.getByRole("searchbox")).toBeVisible();
  },
};

export const Phone: StoryObj = { ...History, globals: phone };
