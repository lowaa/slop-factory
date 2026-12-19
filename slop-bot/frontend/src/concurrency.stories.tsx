import { create } from "@bufbuild/protobuf";
import type { Meta, StoryObj } from "@storybook/react-vite";
import { expect } from "storybook/test";
import { GetDashboardResponseSchema } from "../../webapi/gen/slopbot/web/v1/web_pb";
import { Example } from "./test/example";

export default { title: "Workspace/Concurrency" } satisfies Meta;

const snapshot = create(GetDashboardResponseSchema, { concurrency: [
  { key: "concurrency.max_active", value: "2", source: "override" },
  { key: "concurrency.urgent.max_active", value: "0", source: "file" },
  { key: "concurrency.max_live", value: "6", source: "derived" },
] });

export const Limits: StoryObj = {
  render: () => <Example dark path="/?view=settings" initial={{ state: "connected", snapshot }} />,
  play: async ({ canvas, userEvent }) => {
    await userEvent.click(await canvas.findByRole("button", { name: /Active agents/ }));
    await userEvent.click(canvas.getByLabelText("Reset override"));
    await expect(canvas.getByRole("spinbutton")).toBeDisabled();
    await expect(canvas.getByText("Urgent pool disabled")).toBeVisible();
  },
};
