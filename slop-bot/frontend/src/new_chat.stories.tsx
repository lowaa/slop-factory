import type { Meta, StoryObj } from "@storybook/react-vite";
import { expect } from "storybook/test";
import { Example } from "./test/example";
import { snapshot } from "./test/fixtures";
import { parameters, phone } from "./test/chat";

export default { title: "Chat/New", parameters } satisfies Meta;

export const Configure: StoryObj = {
  render: () => <Example path="/?panel=new" initial={{ state: "connected", snapshot }} />,
  play: async ({ canvas, userEvent }) => {
    const chooser = await canvas.findByRole("combobox", { name: "Harness" });
    await userEvent.type(canvas.getByLabelText("Model"), "example");
    await userEvent.selectOptions(chooser, "alternate");
    await expect(canvas.getByLabelText("Model")).toHaveValue("");
    await userEvent.selectOptions(chooser, "offline");
    await expect(canvas.getByRole("button", { name: "Create conversation" })).toBeDisabled();
  },
};

export const Phone: StoryObj = { ...Configure, globals: phone };
