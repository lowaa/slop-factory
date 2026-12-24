import { useState } from "react";
import { MemoryStore } from "@slop-factory/storage";
import { expect } from "storybook/test";
import type { Meta, StoryObj } from "@storybook/react-vite";
import { useAppearance } from "./theme";
import { Appearance } from "./appearance";

export default {
  title: "Settings/Appearance",
  render: function ThemeSelector() {
    const [store] = useState(() => new MemoryStore());
    return <Appearance {...useAppearance(store)} />;
  },
  parameters: { layout: "padded" },
} satisfies Meta;

export const Keyboard: StoryObj = {
  play: async ({ canvas, userEvent }) => {
    await userEvent.click(canvas.getByLabelText("System"));
    await userEvent.keyboard("{ArrowRight}{ArrowRight}");
    await expect(canvas.getByLabelText("Dark")).toBeChecked();
  },
};
