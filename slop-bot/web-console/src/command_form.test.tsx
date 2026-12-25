import { QueryClientProvider } from "@tanstack/react-query";
import { Code, ConnectError } from "@connectrpc/connect";
import { act, fireEvent, render, screen } from "@testing-library/react";
import { expect, it, vi } from "vitest";
import { Command } from "./command_form";
import { Connected, createCache } from "./queries";

const click = (name: string) => fireEvent.click(screen.getByRole("button", { name }));

it("keeps a lost response retry tied to its submission until explicitly discarded", async () => {
  const cache = createCache();
  const requests: string[] = [];
  async function submit(_: { title: string }, key: string) {
    requests.push(key);
    if (requests.length === 1) throw new ConnectError("offline", Code.Unavailable);
    throw new ConnectError("Check the queue", Code.AlreadyExists);
  }
  render(<QueryClientProvider client={cache}>
    <Connected value>
      <Command name="create" label="New" initial={{ title: "" }} run={submit} repeatable submit="Create">
        {(value, update) => <input value={value.title} onChange={e => update({ title: e.target.value })} />}
      </Command>
    </Connected>
  </QueryClientProvider>);
  vi.useFakeTimers();
  try {
    click("New");
    fireEvent.change(screen.getByRole("textbox"), { target: { value: "Notes" } });
    await act(async () => { click("Create"); });
    click("New");
    // A tab can remain open beyond the query cache's five-minute lifetime.
    act(() => { vi.advanceTimersByTime(600000); });
    click("New");
    await act(async () => { click("Retry submission"); });
    expect(requests).toEqual([requests[0], requests[0]]);
    expect(screen.getByRole("alert").textContent).toBe("Check the queue");
    click("Create");
    expect(requests).toHaveLength(2);
    click("Discard");
    click("New");
    expect(screen.getByRole<HTMLInputElement>("textbox").value).toBe("");
  } finally {
    vi.useRealTimers();
  }
});

it("reads a lost response the shared way and keeps the request ID for the next save", async () => {
  const cache = createCache();
  const requests: string[] = [];
  async function run(_: { title: string }, key: string) {
    requests.push(key);
    throw new ConnectError("Failed to fetch", Code.Unknown);
  }
  render(<QueryClientProvider client={cache}>
    <Connected value>
      <Command name="edit" label="Edit" initial={{ title: "" }} run={run} submit="Save">
        {(value, update) => <input value={value.title} onChange={e => update({ title: e.target.value })} />}
      </Command>
    </Connected>
  </QueryClientProvider>);
  click("Edit");
  fireEvent.change(screen.getByRole("textbox"), { target: { value: "Notes" } });
  await act(async () => { click("Save"); });
  expect(screen.getByRole("alert").textContent).toBe("Outcome unknown. Check the current state before submitting again.");
  expect(requests[0]).toMatch(/^[0-9a-f]{32}$/);
  expect(screen.queryByRole("button", { name: "Retry submission" })).toBeNull();
  await act(async () => { click("Save"); });
  expect(requests).toHaveLength(2);
  expect(requests[1]).toBe(requests[0]);
});
