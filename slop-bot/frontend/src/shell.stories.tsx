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

export default { title: "Workspace/Shell" } satisfies Meta;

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
  play: async ({ canvas, userEvent }) => {
    const item = await canvas.findByRole("link", { name: /component 40$/ });
    item.scrollIntoView({ block: "center" });
    const position = item.getBoundingClientRect().top;
    await expect(position).toBeGreaterThan(0);
    await userEvent.click(item);
    await expect(await canvas.findByRole("heading", { name: "Ticket #40" })).toHaveFocus();
    const narrow = window.innerWidth < 960;
    await expect(canvas.queryByRole("main") === null).toBe(narrow);
    const button = canvas.getByRole("button", { name: narrow ? "Back to work" : "Close ticket" });
    await userEvent.click(button);
    await expect(await canvas.findByRole("link", { name: /component 40$/ })).toHaveFocus();
    await expect(item.getBoundingClientRect().top).toBe(position);
  },
};
