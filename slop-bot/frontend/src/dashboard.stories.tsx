import type { Meta, StoryObj } from "@storybook/react-vite";
import { expect, within } from "storybook/test";
import { Example } from "./test/example";
import { busy, draining, ticketsAway } from "./test/fixtures";

export default {
  title: "Workspace/Dashboard",
  parameters: {
    viewport: { options: { phone: { name: "Phone", styles: { width: "320px", height: "720px" } } } },
  },
} satisfies Meta;

const phone = { viewport: { value: "phone" } };
const connected = { state: "connected", snapshot: busy } as const;

async function expectInsetCaret(filter: HTMLElement) {
  const style = getComputedStyle(filter);
  await expect(style.appearance).toBe("none");
  await expect(style.backgroundImage).not.toBe("none");
  await expect(style.backgroundPositionX).toContain(`100% - ${style.paddingInlineStart}`);
  await expect(new Set(style.backgroundPositionY.split(", "))).toEqual(new Set(["50%"]));
  await expect(parseFloat(style.paddingInlineEnd)).toBeGreaterThanOrEqual(32);
}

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
export const Draining: StoryObj = {
  render: () => <Example path="/?view=dashboard" initial={{ state: "connected", snapshot: draining }} />,
  play: async ({ canvas }) => {
    const banner = within(await canvas.findByRole("region", { name: "Host out of service" }));
    await expect(banner.getByText("Host draining")).toBeVisible();
    await expect(banner.getByText(/Waiting for 1 of 2 agents/)).toBeVisible();
    await expect(banner.getByText("#7 worker-7 · in a turn")).toBeVisible();
    await expect(banner.getByText("slop-bot uncordon")).toBeVisible();
    await expect(canvas.getByText(/finishing its turn/)).toBeVisible();
    await expect(canvas.getByText(/paused by the drain/)).toBeVisible();
  },
};
export const PhoneDraining: StoryObj = {
  ...Draining,
  globals: phone,
  render: () => <Example dark path="/?view=dashboard" initial={{ state: "connected", snapshot: draining }} />,
};
export const Stale: StoryObj = {
  render: () => <Example dark path="/?view=dashboard" initial={{ state: "disconnected", snapshot: busy }} />,
};
export const Queue: StoryObj = {
  render: () => <Example path="/?view=work" initial={connected} />,
  play: async ({ canvas, userEvent }) => {
    const repository = await canvas.findByLabelText("Repository");
    await expectInsetCaret(repository);
    await expectInsetCaret(canvas.getByLabelText("State"));
    await userEvent.selectOptions(repository, "demo");
    await expect(await canvas.findByText("Queue · 1 of 2")).toBeVisible();
    await userEvent.selectOptions(canvas.getByLabelText("State"), "open");
    await expect(await canvas.findByText("No tickets in this selection.")).toBeVisible();
  },
};
export const PhoneQueue: StoryObj = {
  ...Queue,
  globals: phone,
  render: () => <Example dark path="/?view=work" initial={connected} />,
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

export const TicketsAway: StoryObj = {
  render: () => <Example path="/?view=dashboard" initial={{ state: "connected", snapshot: ticketsAway }} />,
  play: async ({ canvas }) => {
    const banner = within(await canvas.findByRole("region", { name: "Tickets unreachable" }));
    await expect(banner.getByText(/The agents carry on/)).toBeVisible();
    await expect(banner.getByText(/connection refused/)).toBeVisible();
    await expect(canvas.getAllByText("#7")[0]).toBeVisible();
  },
};

export const TicketsAwayOnAPhone: StoryObj = {
  ...TicketsAway, globals: { viewport: { value: "phone" } },
  render: () => <Example dark path="/?view=dashboard" initial={{ state: "connected", snapshot: ticketsAway }} />,
};
