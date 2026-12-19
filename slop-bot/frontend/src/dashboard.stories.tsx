import type { Meta, StoryObj } from "@storybook/react-vite";
import { expect, within } from "storybook/test";
import { Example } from "./test/example";
import { busy } from "./test/fixtures";

export default {
  title: "Workspace/Dashboard",
  parameters: {
    viewport: { options: { phone: { name: "Phone", styles: { width: "320px", height: "720px" } } } },
  },
} satisfies Meta;

const phone = { viewport: { value: "phone" } };
const connected = { state: "connected", snapshot: busy } as const;

export const Overview: StoryObj = {
  render: () => <Example path="/?view=dashboard" initial={connected} />,
  play: async ({ canvas }) => {
    await expect(await canvas.findByText("Plan hold")).toBeVisible();
    await expect(canvas.getByText("Background hold")).toBeVisible();
    await expect(canvas.getByText("Include drafts?")).toBeVisible();
    await expect(canvas.getByText("Checking scope")).toBeVisible();
    await expect(canvas.getByText("Share the export helper")).toBeVisible();
    await expect(canvas.getByText("demo · health")).toBeVisible();
  },
};

export const Phone: StoryObj = { ...Overview, globals: phone };
export const Stale: StoryObj = {
  render: () => <Example dark path="/?view=dashboard" initial={{ state: "disconnected", snapshot: busy }} />,
};
export const Queue: StoryObj = {
  render: () => <Example path="/?view=work" initial={connected} />,
  play: async ({ canvas, userEvent }) => {
    await userEvent.selectOptions(await canvas.findByLabelText("Repository"), "demo");
    await expect(await canvas.findByText("Queue · 1 of 2")).toBeVisible();
    await userEvent.selectOptions(canvas.getByLabelText("State"), "open");
    await expect(await canvas.findByText("No tickets in this selection.")).toBeVisible();
  },
};
export const Detail: StoryObj = {
  render: () => <Example dark path="/?view=dashboard&ticket=7" initial={connected} />,
  play: async ({ canvas }) => {
    const detail = within(await canvas.findByRole("complementary"));
    const link = await detail.findByRole("link", { name: "Watch worker-7" });
    await expect(link).toHaveAttribute("href", "/?view=watch&agent=worker-7");
  },
};
export const MobileDetail: StoryObj = { ...Detail, globals: phone };
