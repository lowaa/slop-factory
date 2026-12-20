import type { Meta, StoryObj } from "@storybook/react-vite";
import { expect } from "storybook/test";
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
};

export const Decisions: StoryObj = {
  render: () => <Example path="/?view=attention" initial={{ ...connected, snapshot: attention }} />,
  play: async ({ canvas, userEvent }) => {
    await expect(await canvas.findByText("Recommended · Yes")).toBeVisible();
    await userEvent.click(canvas.getByRole("button", { name: "Yes" }));
    await expect(canvas.getByLabelText("Send answer")).toHaveValue("Yes");
    await userEvent.click(canvas.getByRole("button", { name: "Approve merge…" }));
    await expect(canvas.getByRole("button", { name: "Confirm merge approval" })).toBeVisible();
    await userEvent.click(canvas.getByRole("button", { name: "Cancel" }));
  },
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
