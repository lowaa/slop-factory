import { create } from "@bufbuild/protobuf";
import type { Meta, StoryObj } from "@storybook/react-vite";
import { expect } from "storybook/test";
import { GetDashboardResponseSchema } from "../../webapi/gen/slopbot/web/v1/web_pb";
import { Example } from "./test/example";
import { busy, snapshot } from "./test/fixtures";

export default {
  title: "Workspace/Ticket forms",
  parameters: { viewport: { options: { phone: { name: "Phone", styles: { width: "320px", height: "720px" } } } } },
} satisfies Meta;

const connected = { state: "connected", snapshot: busy } as const;

export const Create: StoryObj = {
  render: () => <Example path="/?view=work" initial={connected} />,
  play: async ({ canvas, userEvent }) => {
    await userEvent.click(await canvas.findByRole("button", { name: "New ticket" }));
    await userEvent.tab();
    await expect(canvas.getByLabelText("Title")).toHaveFocus();
    await userEvent.type(canvas.getByLabelText("Title"), "Check mobile styles");
    await userEvent.click(canvas.getByLabelText("demo"));
    await expect(canvas.getByLabelText("demo · primary")).toBeChecked();
    await expect(canvas.getByText(/scripted · Plan hold/)).toBeVisible();
  },
};

export const WaitsForAnotherHost: StoryObj = {
  render: () => <Example path="/?view=work&ticket=1" initial={connected} />,
  play: async ({ canvas, userEvent }) => {
    await expect(await canvas.findByText("Won’t start here: needs gpu; this host provides host:den.")).toBeVisible();
    await userEvent.click(canvas.getByRole("button", { name: "Edit ticket" }));
    await expect(canvas.getByLabelText(/^Needs/)).toHaveValue("gpu");
  },
};

export const WorkedOnAnotherHost: StoryObj = {
  render: () => <Example path="/?view=work&ticket=3" initial={{ state: "connected", snapshot }} />,
  play: async ({ canvas }) => {
    await expect(await canvas.findByText("Worked on den. Its agent is there, not on this host.")).toBeVisible();
    if (window.innerWidth >= 960) await expect(canvas.getByRole("link", { name: /component 3 .*worked on den/ })).toBeVisible();
  },
};

export const Phone: StoryObj = {
  ...Create, globals: { viewport: { value: "phone" } },
  render: () => <Example dark path="/?view=work" initial={connected} />,
};

export const Edit: StoryObj = {
  render: () => <Example dark path="/?view=work&ticket=2" initial={connected} />,
  play: async ({ canvas, userEvent }) => {
    await userEvent.click(await canvas.findByRole("button", { name: "Edit ticket" }));
    await expect(canvas.getByLabelText("Title")).toHaveValue("Review sample component 2");
  },
};

// Two sample repos: trial opts into the team workflow while the global
// default is off, plain inherits it.
const twoRepos = {
  state: "connected",
  snapshot: create(GetDashboardResponseSchema, {
    workflowDefault: { on: false, source: "file" },
    repositories: [{ name: "trial", workflowDefault: true }, { name: "plain" }],
  }),
} as const;

export const WorkflowDefaultFollowsThePrimaryRepo: StoryObj = {
  render: () => <Example path="/?view=work" initial={twoRepos} />,
  play: async ({ canvas, userEvent }) => {
    await userEvent.click(await canvas.findByRole("button", { name: "New ticket" }));
    const choice = canvas.getByRole("combobox", { name: /Team workflow/ });
    await expect(choice).toHaveDisplayValue("Default: Out · workflow.enabled, from the config file");
    await userEvent.click(canvas.getByLabelText("trial"));
    await expect(choice).toHaveDisplayValue("Default: In · repo trial's own default");
    await userEvent.click(canvas.getByLabelText("plain"));
    await expect(choice).toHaveDisplayValue("Default: In · repo trial's own default");
    // Clearing the primary makes plain the primary: it inherits, so out.
    await userEvent.click(canvas.getByLabelText("trial · primary"));
    await expect(canvas.getByLabelText("plain · primary")).toBeChecked();
    await expect(choice).toHaveDisplayValue("Default: Out · workflow.enabled, from the config file");
  },
};
