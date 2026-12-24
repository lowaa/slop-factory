import type { Meta, StoryObj } from "@storybook/react-vite";
import { expect } from "storybook/test";
import { adminKey, ServiceBench } from "../test/voice_service";
import { KeyForm } from "./key_form";

export default { title: "Slop Voice/Admin key", component: KeyForm } satisfies Meta;

const bench = new ServiceBench();
const Form = ({ refused }: { refused: boolean }) => <div className="voice-service"><KeyForm admin={bench.admin} refused={refused} /></div>;

export const Asking: StoryObj = {
  render: () => <Form refused={false} />,
  play: async ({ canvas, userEvent }) => {
    const field = await canvas.findByLabelText("Admin key");
    // Neither shown, nor something a submitted form would put in an address.
    await expect(field).toHaveAttribute("type", "password");
    await expect(field).not.toHaveAttribute("name");
    await userEvent.type(field, ` ${adminKey} {Enter}`);
    await expect(bench.calls.at(-1)?.key).toBe(adminKey);
  },
};

export const Refused: StoryObj = {
  render: () => <Form refused />,
  play: async ({ canvas }) => {
    await expect(await canvas.findByRole("alert")).toHaveTextContent("Slop Voice didn’t take that key.");
    await expect(canvas.getByLabelText("Admin key")).toBeInvalid();
  },
};
