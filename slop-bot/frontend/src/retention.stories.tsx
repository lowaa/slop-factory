import { create } from "@bufbuild/protobuf";
import type { Meta, StoryObj } from "@storybook/react-vite";
import { expect, fn } from "storybook/test";
import { PreviewRetentionResponseSchema } from "../../webapi/gen/slopbot/web/v1/retention_pb";
import { Connected } from "./queries";
import { Review } from "./retention";
import { parameters, phone } from "./test/chat";
import "./command_form.scss";

const plan = create(PreviewRetentionResponseSchema, {
  defaultWindow: "90 days", linkedWindow: "120 days",
  groups: [
    { id: "24", status: "cancelled", records: { agents: 2n, comments: 6n }, early: true, deadline: "2027-03-04T08:00:00Z" },
    { id: "conversation:9", status: "global", hold: "pinned conversation" },
  ],
});

export default {
  title: "Workspace/Retention", parameters, component: Review,
  args: { plan, automaticScope: false, busy: false, confirm: fn(), close: fn() },
  decorators: [Story => <Connected value><main className="settings"><div className="command retention">
    <form><Story /></form>
  </div></main></Connected>],
} satisfies Meta<typeof Review>;

export const Early: StoryObj<typeof Review> = {
  play: async ({ canvas, userEvent }) => {
    await userEvent.click(canvas.getByRole("button", { name: "Review deletion" }));
    const remove = canvas.getByRole("button", { name: "Delete permanently" });
    await expect(remove).toBeDisabled();
    await userEvent.click(canvas.getByRole("checkbox"));
    await expect(remove).toBeEnabled();
  },
};

export const Phone: StoryObj<typeof Review> = { ...Early, globals: phone };
