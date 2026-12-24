import { create } from "@bufbuild/protobuf";
import type { Meta, StoryObj } from "@storybook/react-vite";
import { expect } from "storybook/test";
import { GetDashboardResponseSchema } from "../../webapi/gen/slopbot/web/v1/web_pb";
import { Example } from "./test/example";

export default { title: "Workspace/Team workflow default" } satisfies Meta;

const snapshot = create(GetDashboardResponseSchema, { workflowDefault: { on: false, source: "default" } });

export const Switch: StoryObj = {
  render: () => <Example path="/?view=settings" initial={{ state: "connected", snapshot }} />,
  play: async ({ canvas, userEvent }) => {
    await userEvent.click(await canvas.findByRole("button", { name: /Workflow default for new tickets the user files · Off · default/ }));
    await expect(canvas.getByText(/A ticket the user explicitly puts in the workflow/)).toBeVisible();
    const toggle = canvas.getByRole("switch", { name: "Workflow default for new tickets the user files" });
    await expect(toggle).not.toBeChecked();
    await userEvent.click(toggle);
    await expect(toggle).toBeChecked();
  },
};

export const RepositoryDefaults: StoryObj = {
  render: () => <Example path="/?view=settings" initial={{ state: "connected", snapshot: create(GetDashboardResponseSchema, {
    workflowDefault: { on: true, source: "override" },
    repositories: [{ name: "trial", workflowDefault: true }, { name: "quiet", workflowDefault: false }, { name: "plain" }],
  }) }} />,
  play: async ({ canvas }) => {
    await expect(await canvas.findByRole("heading", { name: "Repository defaults" })).toBeVisible();
    await expect(canvas.getByText("Repo trial")).toBeVisible();
    await expect(canvas.getByText("Repo quiet")).toBeVisible();
    await expect(canvas.queryByText("Repo plain")).toBeNull();
    await expect(canvas.getByText(/Remove the key to follow the switch above again/)).toBeVisible();
  },
};
