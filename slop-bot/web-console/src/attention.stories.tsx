import type { Meta, StoryObj } from "@storybook/react-vite";
import { expect } from "storybook/test";
import { create } from "@bufbuild/protobuf";
import { AttentionSchema, MessageSchema, TicketSchema } from "../../webapi/gen/slopbot/web/v1/web_pb";
import { Example } from "./test/example";
import { busy } from "./test/fixtures";

export default {
  title: "Workspace/Needs attention",
  parameters: {
    viewport: { options: { phone: { name: "Phone", styles: { width: "320px", height: "720px" } } } },
  },
} satisfies Meta;

const phone = { viewport: { value: "phone" } };
const connected = { state: "connected", snapshot: busy } as const;

const attention = {
  ...busy,
  agents: busy.agents.map(a => a.ticket === "8" ? { ...a, state: "waiting_merge" } : a),
  questions: [{ ...busy.questions[0], recommend: "Yes" }],
  unread: [
    ...[1n, 2n].map(id => create(MessageSchema, { id, sender: "worker-8", kind: "system", ticket: "8", body: "worker-8 keeps stopping without saying why" })),
    create(MessageSchema, { id: 3n, sender: "worker-7", kind: "system", ticket: "7", body: "worker-7 has gone quiet for 15m mid-turn." }),
    create(MessageSchema, {
      id: 4n, sender: "user", kind: "system",
      body: "On GitHub, pull request octo/app#4 (Change): https://github.com/octo/app/pull/4\n\n@ann commented\n> see https://elsewhere.example/",
      links: [{ label: "octo/app#4", url: "https://github.com/octo/app/pull/4" }, { label: "not one", url: "javascript:alert(1)" }],
    }),
  ],
  queue: [...busy.queue, create(TicketSchema, { id: "9", title: "Tidy the export helper", status: "open", repos: ["demo"],
    putOff: true, putOffReason: "After the release" })],
  attention: create(AttentionSchema, { count: 6n, items: [...busy.attention!.items, { kind: "merge", count: 1n, agent: "worker-8", ticket: "8" },
    { kind: "stalled", count: 1n, agent: "worker-7", ticket: "7", messageIds: [3n] }, { kind: "unassigned", count: 1n, ticket: "8" },
    { kind: "cancelled_blocker", count: 1n, ticket: "12", text: "Move the parser", dependents: ["7", "8"] },
    { kind: "doctor", count: 1n, check: "harness codex, signed in", text: "not signed in: Not logged in" }],
    putOff: [{ kind: "put_off", count: 1n, ticket: "9" }],
    unreadCount: 3n, unread: [{ kind: "message", count: 2n, agent: "worker-8", ticket: "8", messageIds: [1n, 2n] },
      { kind: "message", count: 1n, messageIds: [4n] }] }),
};

export const Decisions: StoryObj = {
  render: () => <Example path="/?view=attention" initial={{ ...connected, snapshot: attention }} />,
  play: async ({ canvas, userEvent }) => {
    await expect(await canvas.findByText("Recommended · Yes")).toBeVisible();
    await expect(canvas.getByRole("heading", { name: "Needs attention · 6" })).toBeVisible();
    await expect(canvas.getByRole("heading", { name: "Stalled worker" })).toBeVisible();
    await expect(canvas.getByText(/worker-7 has gone quiet for 15m mid-turn\. Steer it/)).toBeVisible();
    await expect(canvas.getByRole("heading", { name: "Agent-filed ticket" })).toBeVisible();
    await expect(canvas.getByRole("heading", { name: "Failing check" })).toBeVisible();
    await expect(canvas.getByText("harness codex, signed in")).toBeVisible();
    await expect(canvas.getByText("not signed in: Not logged in")).toBeVisible();
    await expect(canvas.getByRole("heading", { name: "Message from worker-8 · 2 times" })).toBeVisible();
    await expect(canvas.getByRole("heading", { name: "Unread messages · 3" })).toBeVisible();
    await expect(canvas.getByRole("heading", { name: "Put off · 1" })).toBeVisible();
    await expect(canvas.getByText("After the release")).toBeVisible();
    await expect(canvas.getByRole("button", { name: "Bring back #9" })).toBeEnabled();
    await expect(canvas.getByRole("button", { name: "Not now" })).toBeEnabled();
    await userEvent.type(canvas.getByLabelText("Reason to put it off (optional)"), "Later");
    await expect(canvas.getAllByText("worker-8 keeps stopping without saying why")).toHaveLength(1);
    await expect(canvas.getByRole("link", { name: "octo/app#4" })).toHaveAttribute("href", "https://github.com/octo/app/pull/4");
    await expect(canvas.queryByRole("link", { name: "not one" })).toBeNull();
    await expect(canvas.queryByRole("link", { name: /elsewhere/ })).toBeNull();
    await userEvent.click(canvas.getByRole("button", { name: "Yes" }));
    await expect(canvas.getByLabelText("Send answer")).toHaveValue("Yes");
    await userEvent.click(canvas.getByRole("button", { name: "Approve merge…" }));
    await expect(canvas.getByRole("button", { name: "Confirm merge approval" })).toBeVisible();
    await userEvent.click(canvas.getByRole("button", { name: "Cancel" }));
  },
};

export const SettlesACancelledBlocker: StoryObj = {
  render: () => <Example path="/?view=attention" initial={{ ...connected, snapshot: attention }} />,
  play: async ({ canvas, userEvent }) => {
    await expect(await canvas.findByRole("heading", { name: "Cancelled, but still waited on" })).toBeVisible();
    await expect(canvas.getByRole("link", { name: "#12 Move the parser" })).toBeVisible();
    await userEvent.click(canvas.getByRole("button", { name: "Settle" }));
    const choice = canvas.getByLabelText("What the waiting tickets do");
    await expect(canvas.queryByRole("option", { name: "Leave them waiting" })).toBeNull();
    await userEvent.selectOptions(choice, "Wait on another ticket instead");
    await expect(canvas.getByLabelText("Replacement ID")).toBeRequired();
  },
};

export const PhoneSettlesACancelledBlocker: StoryObj = {
  ...SettlesACancelledBlocker, globals: phone,
  render: () => <Example dark path="/?view=attention" initial={{ ...connected, snapshot: attention }} />,
};

export const PhoneDecisions: StoryObj = {
  ...Decisions, globals: phone,
  render: () => <Example dark path="/?view=attention" initial={{ ...connected, snapshot: attention }} />,
};

export const Discuss: StoryObj = {
  render: () => <Example path="/?view=attention" initial={{ ...connected, snapshot: attention }} />,
  play: async ({ canvas, userEvent }) => {
    await userEvent.click(await canvas.findByRole("button", { name: "Discuss with orchestrator" }));
    await expect(await canvas.findByText("Conversations for ticket #7")).toBeVisible();
    await expect(canvas.getByRole("link", { name: /Review component/ })).toHaveAttribute("href", expect.stringContaining("ask=5"));
    await userEvent.click(canvas.getByText(/Question #5 · Include drafts/));
    await expect(canvas.getByText("Worker recommendation · Yes")).toBeVisible();
    await userEvent.click(canvas.getByRole("link", { name: "New ticket chat" }));
    await expect(await canvas.findByLabelText("Ticket ID")).toHaveAttribute("readonly");
    await expect(canvas.queryByLabelText("Send answer")).toBeNull();
  },
};

export const PhoneDiscussion: StoryObj = {
  ...Discuss, globals: phone,
  render: () => <Example dark path="/?view=attention" initial={{ ...connected, snapshot: attention }} />,
};
