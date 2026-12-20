import type { Meta, StoryObj } from "@storybook/react-vite";
import { expect, fn } from "storybook/test";
import { ControlOffer } from "./worker_control";
import "./watch.scss";

export default {
  title: "Workspace/Worker control",
  component: ControlOffer,
  decorators: [Story => <div className="shell"><div className="worker-control"><Story /></div></div>],
  args: { attach: fn(), reconnect: false },
} satisfies Meta<typeof ControlOffer>;

type Story = StoryObj<typeof ControlOffer>;
export const Live: Story = {
  args: { info: { mode: "join", state: "working", holder: "" } },
  play: async ({ canvas, userEvent, args }) => {
    await userEvent.click(canvas.getByRole("button", { name: "Join live" }));
    await expect(args.attach).toHaveBeenCalledWith("join");
  },
};
export const Handover: Story = {
  args: { info: { mode: "handover", state: "working", holder: "" } },
};
export const Pending: Story = {
  args: { info: { mode: "", state: "working", holder: "web" } },
};
export const CLI: Story = {
  args: { info: { mode: "", state: "attached", holder: "cli" } },
  play: async ({ canvas }) => {
    await expect(canvas.getByText("CLI · in control")).toBeVisible();
    await expect(canvas.queryByRole("button")).toBeNull();
  },
};
export const Unsupported: Story = {
  args: { info: { mode: "", state: "working", holder: "" } },
};
