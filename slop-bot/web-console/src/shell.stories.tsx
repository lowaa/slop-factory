import type { Meta, StoryObj } from "@storybook/react-vite";
import { expect } from "storybook/test";
import { Example } from "./test/example";
import { snapshot } from "./test/fixtures";

export default {
  title: "Workspace/Shell",
  parameters: {
    viewport: { options: { phone: { name: "Phone", styles: { width: "375px", height: "740px" } } } },
  },
} satisfies Meta;

const phone = { viewport: { value: "phone" } };

export const Standalone: StoryObj = {
  render: () => <Example initial={{ state: "disconnected" }} />,
};

export const Empty: StoryObj = {
  render: () => <Example initial={{ state: "connected" }} />,
  play: async ({ canvas }) => {
    await expect(canvas.getByRole("link", { name: "All pages" })).toHaveAttribute("href", "/");
  },
};

export const Error: StoryObj = {
  render: () => <Example initial={{ state: "error" }} />,
};

export const DarkSettings: StoryObj = {
  render: () => <Example dark path="/?view=settings" initial={{ state: "disconnected" }} />,
};

export const Ticket: StoryObj = {
  render: () => <Example dark path="/?view=work&ticket=2" initial={{ state: "connected", snapshot }} />,
};

export const ReturnToTicketList: StoryObj = {
  render: () => <Example path="/?view=work" initial={{ state: "connected", snapshot }} />,
  play: async ({ canvas, userEvent, globals }) => {
    const item = await canvas.findByRole("link", { name: /component 40 / });
    item.scrollIntoView({ block: "center" });
    const position = item.getBoundingClientRect().top;
    await expect(position).toBeGreaterThan(0);
    await userEvent.click(item);
    await expect(await canvas.findByRole("heading", { name: "Ticket #40" })).toHaveFocus();
    const narrow = globals.viewport?.value === "phone";
    await expect(window.innerWidth < 960).toBe(narrow);
    await expect(canvas.queryByRole("main") === null).toBe(narrow);
    const button = canvas.getByRole("button", { name: narrow ? "Back to work" : "Close ticket" });
    await userEvent.click(button);
    await expect(await canvas.findByRole("link", { name: /component 40 / })).toHaveFocus();
    await expect(item.getBoundingClientRect().top).toBe(position);

    const visit = async (name: string) => {
      if (narrow) await userEvent.click(canvas.getByLabelText("Open navigation"));
      await userEvent.click(await canvas.findByRole("link", { name }));
      await canvas.findByRole("heading", { name });
    };
    await visit("Settings");
    await visit("Work");
    const restored = await canvas.findByRole("link", { name: /component 40 / });
    await expect(restored.getBoundingClientRect().top).toBe(position);
  },
};

export const MobileStandalone: StoryObj = { ...Standalone, globals: phone };
export const MobileSettings: StoryObj = { ...DarkSettings, globals: phone };
export const MobileTicket: StoryObj = { ...Ticket, globals: phone };
export const MobileReturnToTicketList: StoryObj = { ...ReturnToTicketList, globals: phone };

export const NetworkListener: StoryObj = {
  render: () => <Example initial={{ state: "connected", exposed: true }} />,
};

export const MobileNetworkListener: StoryObj = {
  ...NetworkListener,
  globals: phone,
  play: async ({ canvas, userEvent }) => {
    await expect(canvas.getByText("Connected")).toBeInTheDocument();
    await expect(canvas.getByRole("alert")).toHaveTextContent(/developer access/);
    const mark = canvas.getByRole("button", { name: "No login" });
    await userEvent.click(mark);
    await expect(document.querySelector(":popover-open")).toBeVisible();
    await userEvent.click(mark);
    await expect(document.querySelector(":popover-open")).toBeNull();
    await expect(mark).toBeVisible();
  },
};

export const MobileNetworkError: StoryObj = {
  globals: phone,
  render: () => <Example dark path="/?menu=open" initial={{ state: "error", exposed: true }} />,
};
