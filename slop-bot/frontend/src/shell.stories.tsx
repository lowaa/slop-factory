import { useState } from "react";
import { TestRouterProvider } from "@slop-factory/router/testing/provider";
import { MemoryStore } from "@slop-factory/storage";
import type { Meta, StoryObj } from "@storybook/react-vite";
import { expect } from "storybook/test";
import type { Connection } from "./model";
import { Shell } from "./shell";
import { tickets } from "./test/fixtures";

function Example({ path = "/", initial, dark }: { path?: string; initial: Connection; dark?: boolean }) {
  const [store] = useState(() => {
    const preferences = new MemoryStore();
    if (dark) preferences.set("slop-bot.theme", "dark");
    return preferences;
  });
  const [connection, setConnection] = useState<Connection>(initial);
  const recover = () => setConnection({ state: "connected", tickets });
  return (
    <TestRouterProvider initialPath={path}>
      <Shell preferences={store} connection={connection.state === "error" ? { ...connection, retry: recover } : connection} />
    </TestRouterProvider>
  );
}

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
};

export const Error: StoryObj = {
  render: () => <Example initial={{ state: "error" }} />,
};

export const DarkSettings: StoryObj = {
  render: () => <Example dark path="/?view=settings" initial={{ state: "disconnected" }} />,
};

export const Ticket: StoryObj = {
  render: () => <Example dark path="/?view=work&ticket=2" initial={{ state: "connected", tickets }} />,
};

export const ReturnToTicketList: StoryObj = {
  render: () => <Example path="/?view=work" initial={{ state: "connected", tickets }} />,
  play: async ({ canvas, userEvent, globals }) => {
    const item = await canvas.findByRole("link", { name: /component 40$/ });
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
    await expect(await canvas.findByRole("link", { name: /component 40$/ })).toHaveFocus();
    await expect(item.getBoundingClientRect().top).toBe(position);

    const visit = async (name: string) => {
      if (narrow) await userEvent.click(canvas.getByLabelText("Open navigation"));
      await userEvent.click(await canvas.findByRole("link", { name }));
      await canvas.findByRole("heading", { name });
    };
    await visit("Settings");
    await visit("Work");
    const restored = await canvas.findByRole("link", { name: /component 40$/ });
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

export const MobileNetworkError: StoryObj = {
  globals: phone,
  render: () => <Example dark path="/?menu=open" initial={{ state: "error", exposed: true }} />,
};
