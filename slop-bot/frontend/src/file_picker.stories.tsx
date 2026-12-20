import { create } from "@bufbuild/protobuf";
import { MediaSchema } from "../../webapi/gen/slopbot/web/v1/media_pb";
import type { Meta, StoryObj } from "@storybook/react-vite";
import { expect } from "storybook/test";
import { Composer } from "./composer";
import { Draft } from "./chat_draft";
import { Example } from "./test/example";
import { options, parameters, phone, running } from "./test/chat";

export default { title: "Chat/File picker", parameters } satisfies Meta;

export const WithFiles: StoryObj = {
  globals: phone,
  render: () => {
    const draft = new Draft(running.id);
    draft.attach(create(MediaSchema, { id: "result", displayName: "Report.md", ticket: "7", revision: 2n }));
    return <Example initial={{ state: "connected", chat: (
      <Composer chat={running} draft={draft} continuation={false} harness={options.harnesses[0]}
        queueLimit={options.queueLimit} connected refresh={() => {}} />
    ) }} />;
  },
  play: async ({ canvas, userEvent }) => {
    await expect(canvas.getByLabelText("Choose files")).toHaveAttribute("multiple");
    await expect(canvas.getByLabelText("Camera")).toHaveAttribute("capture", "environment");
    await expect(await canvas.findByText("Report.md · #7 v2")).toBeVisible();
    await expect(canvas.getByText(/Unsupported/)).toBeVisible();
    await userEvent.click(canvas.getByRole("button", { name: "Remove" }));
    await expect(canvas.getByRole("button", { name: "Queue" })).toBeDisabled();
  },
};
