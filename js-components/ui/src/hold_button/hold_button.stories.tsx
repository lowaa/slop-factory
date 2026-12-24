import type { Meta, StoryObj } from "@storybook/react-vite";
import { expect, fn } from "storybook/test";
import HoldButton from "./hold_button";

const meta: Meta<typeof HoldButton> = {
  title: "components/HoldButton",
  component: HoldButton,
  args: { children: "Hold to talk", onPress: fn(), onRelease: fn(), onCancel: fn() },
};

export default meta;
type Story = StoryObj<typeof HoldButton>;

export const Resting: Story = {};
export const Disabled: Story = { args: { disabled: true } };

export const Held: Story = {
  play: async ({ canvas, args, userEvent }) => {
    canvas.getByRole("button").focus();
    await userEvent.keyboard("[Space>]");
    await expect(args.onPress).toHaveBeenCalledOnce();
    await expect(args.onRelease).not.toHaveBeenCalled();
  },
};

export const LetGo: Story = {
  play: async ({ canvas, args, userEvent }) => {
    canvas.getByRole("button").focus();
    await userEvent.keyboard("[Space]");
    await expect(args.onRelease).toHaveBeenCalledOnce();
    await expect(args.onCancel).not.toHaveBeenCalled();
  },
};
