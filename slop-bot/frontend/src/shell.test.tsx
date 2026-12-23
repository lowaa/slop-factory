import { useState } from "react";
import { afterAll, beforeAll, expect, it } from "vitest";
import { renderWithRouter } from "@slop-factory/router/testing";
import { MemoryStore } from "@slop-factory/storage";
import { screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { http, HttpResponse } from "msw/http";
import { setupServer } from "msw/node";
import type { Connection } from "./model";
import { Shell } from "./shell";
import { QueryClientProvider } from "@tanstack/react-query";
import { busy, fixtureCache, snapshot, tickets } from "./test/fixtures";

const link = (name: string) => screen.getByRole("link", { name });
const fixture = "https://fixture.invalid/workspace";
const server = setupServer(http.get(fixture, () => HttpResponse.json(tickets)));
beforeAll(() => server.listen({ onUnhandledFrame: "error" }));
afterAll(() => server.close());

function RetryFixture() {
  const [store] = useState(() => new MemoryStore());
  const [connection, setConnection] = useState<Connection>({ state: "error", retry });

  function retry() {
    void fetch(fixture).then(async response => {
      if (response.ok) setConnection({ state: "connected", snapshot: { ...snapshot, queue: await response.json() } });
    });
  }

  return <Shell preferences={store} connection={connection} />;
}

it("keeps the selected view through a failed retry and a successful one", async () => {
  const user = userEvent.setup();
  server.use(http.get(fixture, () => new HttpResponse(null, { status: 503 }), { once: true }));
  await renderWithRouter(<QueryClientProvider client={fixtureCache()}><RetryFixture /></QueryClientProvider>,
    { initialPath: "/?view=work" });
  const retry = screen.getByRole("button", { name: "Try again" });
  await user.click(retry);
  expect(screen.getByRole("alert").textContent).toContain("Couldn’t load");
  await user.click(retry);
  expect(await screen.findByText(tickets[0].title)).toBeDefined();
});

it("keeps accessible navigation in the collapsed rail and restores scroll and focus", async () => {
  const user = userEvent.setup();
  await renderWithRouter(<QueryClientProvider client={fixtureCache()}>
    <Shell preferences={new MemoryStore()} connection={{ state: "connected", snapshot }} />
  </QueryClientProvider>);
  await user.click(screen.getByRole("button", { name: "Collapse navigation" }));
  await user.click(link("Work"));
  const list = await screen.findByRole("list");
  list.closest(".scroll")!.scrollTop = 320;
  await user.click(link("Attention"));
  await screen.findByText("You’re all caught up");
  await user.click(link("History"));
  await screen.findByText("No past tickets.");
  await user.click(link("Work"));
  expect((await screen.findByRole("list")).closest(".scroll")!.scrollTop).toBe(320);
  const ticket = screen.getByRole("link", { name: /component 4 / });
  ticket.focus();
  await user.keyboard("{Enter}");
  expect(await screen.findByRole("heading", { name: "Ticket #4" })).toBe(document.activeElement);
  await user.keyboard("{Escape}");
  await screen.findByRole("link", { name: /component 4 / });
  expect(document.activeElement).toBe(ticket);
  await user.click(link("Conversations"));
  await screen.findByRole("heading", { name: "Global chat" });
});

it("returns from a missing ticket without rendering an unrelated ticket", async () => {
  const user = userEvent.setup();
  await renderWithRouter(<QueryClientProvider client={fixtureCache()}>
    <Shell preferences={new MemoryStore()} connection={{ state: "connected", snapshot }} />
  </QueryClientProvider>,
    { initialPath: "/?view=work&ticket=999" });
  expect(screen.getByText("This ticket is unavailable.")).toBeDefined();
  await user.click(screen.getByRole("button", { name: "Close ticket" }));
  expect(screen.queryByRole("complementary")).toBeNull();
});

it("keeps a deep link independent of the queue and shows the comment and review target", async () => {
  await renderWithRouter(<QueryClientProvider client={fixtureCache()}>
    <Shell preferences={new MemoryStore()} connection={{ state: "connected", snapshot: { ...snapshot, queue: [] } }} />
  </QueryClientProvider>, { initialPath: "/?view=work&ticket=7" });
  expect(screen.getByText("No tickets in this selection.")).toBeDefined();
  expect(screen.getByText("Use UTF-8.")).toBeDefined();
  expect(link("demo #3").getAttribute("href")).toBe("https://example.invalid/demo/pull/3");
  expect(link("#8 Publish notes").getAttribute("href")).toContain("ticket=8");
});

it.each(["pending", "disconnected"] as const)("shows %s without claiming the queue is empty", async state => {
  await renderWithRouter(<QueryClientProvider client={fixtureCache()}>
    <Shell preferences={new MemoryStore()} connection={{ state }} />
  </QueryClientProvider>, { initialPath: "/?view=work" });
  expect(screen.getByText(state === "pending" ? "Loading workspace…" : "Slop-bot is disconnected")).toBeDefined();
  expect(screen.queryByText("No tickets yet")).toBeNull();
});

it("explains empty successful snapshots on the dashboard and linked views", async () => {
  const user = userEvent.setup();
  await renderWithRouter(<QueryClientProvider client={fixtureCache()}>
    <Shell preferences={new MemoryStore()} connection={{ state: "connected", snapshot: { ...snapshot, queue: [] } }} />
  </QueryClientProvider>, { initialPath: "/?view=dashboard" });
  expect(screen.getByText("No active or waiting agents.")).toBeDefined();
  expect(screen.getByText("No open debt.")).toBeDefined();
  expect(screen.getByText("No tickets in the queue.")).toBeDefined();
  expect(screen.getByText("No recent completions.")).toBeDefined();
  await user.click(link("Debt"));
  expect(await screen.findByText("No open debt.")).toBeDefined();
  await user.click(link("Agents"));
  expect(await screen.findByText("No active or waiting agents.")).toBeDefined();
});

it("restores focus to the originating link when the agent and queue share a ticket", async () => {
  const user = userEvent.setup();
  await renderWithRouter(<QueryClientProvider client={fixtureCache()}>
    <Shell preferences={new MemoryStore()} connection={{ state: "connected", snapshot: busy }} />
  </QueryClientProvider>, { initialPath: "/?view=dashboard" });
  const queueLink = screen.getByRole("link", { name: /Export notes in progress/ });
  await user.click(queueLink);
  await screen.findByRole("heading", { name: "Ticket #7" });
  await user.keyboard("{Escape}");
  expect(document.activeElement).toBe(queueLink);
});

function PendingQuestion() {
  const [store] = useState(() => new MemoryStore());
  const [connection, setConnection] = useState<Connection>({ state: "error", retry() {
    setConnection({ state: "connected", snapshot: busy });
  } });
  return <Shell preferences={store} connection={connection} />;
}

it.each(["5", "99"])("focuses the exact question or its stale notice after initial load for #%s", async id => {
  await renderWithRouter(<QueryClientProvider client={fixtureCache()}><PendingQuestion /></QueryClientProvider>,
    { initialPath: "/?view=attention&item=ask-" + id });
  await userEvent.setup().click(screen.getByRole("button", { name: "Try again" }));
  const target = id === "5" ? "Question #5" : "Question #99 is no longer pending.";
  expect(await screen.findByText(target)).toBe(document.activeElement);
});
