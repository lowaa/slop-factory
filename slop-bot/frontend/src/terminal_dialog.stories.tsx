import { useRef, useState } from "react";
import type { Meta, StoryObj } from "@storybook/react-vite";
import { expect, fn } from "storybook/test";
import { Paste } from "./terminal_dialog";

function Review({ text, send }: { text: string; send: () => void }) {
  const [draft, edit] = useState<string | undefined>(text);
  const field = useRef<HTMLTextAreaElement>(null);
  return (
    <div className="shell">
      <div className="terminal-dialog">
        {draft !== undefined && <Paste draft={draft} field={field} edit={edit} send={send} />}
      </div>
    </div>
  );
}

export default {
  title: "Workspace/Terminal paste",
  component: Review,
  args: { send: fn() },
} satisfies Meta<typeof Review>;

type Story = StoryObj<typeof Review>;

export const ReviewLine: Story = {
  args: { text: "first\nsecond" },
  play: async ({ args, canvas, userEvent }) => {
    const submit = canvas.getByRole("button", { name: "Send without Enter" });
    await expect(submit).toBeDisabled();
    const field = canvas.getByRole("textbox");
    await userEvent.clear(field);
    await userEvent.type(field, "one line");
    await expect(args.send).not.toHaveBeenCalled();
    await userEvent.click(submit);
    await expect(args.send).toHaveBeenCalledOnce();
  },
};

export const EscapeSequence: Story = {
  args: { text: "\x1b[201~" },
  play: async ({ canvas }) => {
    await expect(canvas.getByRole("button", { name: "Send without Enter" })).toBeDisabled();
  },
};

export const TooManyBytes: Story = {
  args: { text: "é".repeat(8193) },
  play: async ({ canvas }) => {
    await expect(canvas.getByRole("button", { name: "Send without Enter" })).toBeDisabled();
  },
};
