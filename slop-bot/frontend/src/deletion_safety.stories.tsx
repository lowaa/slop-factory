import { create } from "@bufbuild/protobuf";
import type { Meta, StoryObj } from "@storybook/react-vite";
import { expect } from "storybook/test";
import { GetDashboardResponseSchema } from "../../webapi/gen/slopbot/web/v1/web_pb";
import { Example } from "./test/example";

export default { title: "Workspace/Safe deletion" } satisfies Meta;

const snapshot = create(GetDashboardResponseSchema, { deletion: [
  { key: "ticketing.safe_linked_ticket_deletion", on: false, source: "override" },
  { key: "ticketing.safe_github_backed_ticket_deletion", on: true, source: "default" },
] });

export const Switches: StoryObj = {
  render: () => <Example path="/?view=settings" initial={{ state: "connected", snapshot }} />,
  play: async ({ canvas, userEvent }) => {
    await userEvent.click(await canvas.findByRole("button", { name: /Safe linked ticket deletion · Off · overrides the config file/ }));
    await expect(canvas.getByText(/the waiting tickets lose it as a blocker/)).toBeVisible();
    const toggle = canvas.getByRole("switch", { name: "Safe linked ticket deletion" });
    await expect(toggle).not.toBeChecked();
    await userEvent.click(canvas.getByLabelText("Put back the config file's value"));
    await expect(toggle).toBeDisabled();

    await userEvent.click(canvas.getByRole("button", { name: /Safe GitHub-backed ticket deletion · On · default/ }));
    await expect(canvas.getByText(/The issue stays on GitHub/)).toBeVisible();
    await expect(canvas.queryAllByLabelText("Put back the config file's value")).toHaveLength(1);
  },
};
