import type { Meta, StoryObj } from "@storybook/react-vite";
import { expect } from "storybook/test";
import { parameters, phone } from "../test/chat";
import { simulated } from "../test/speech";
import { ConversationSpeech } from "./conversation";

export default { title: "Speech/Conversation", parameters: { ...parameters, layout: "padded" } } satisfies Meta;

export const HandsFreePhone: StoryObj = {
  globals: phone,
  render: () => <main><ConversationSpeech provider={simulated} kind="answer" decision="Ticket 7, question 5. Include drafts?"
    target="Send answer to worker 1 for ticket 7, question 5" text="" busy={false} disabled={false}
    dictate={() => {}} confirm={() => {}} /></main>,
  play: async ({ canvas, userEvent }) => {
    await userEvent.click(canvas.getByRole("button", { name: "Speech" }));
    const start = canvas.getByRole("button", { name: "Hands-free" });
    await expect(start).toBeDisabled();
    await userEvent.click(canvas.getByLabelText(/Allow the browser/));
    start.focus();
    await userEvent.keyboard("{Enter}");
    await expect(canvas.getByRole("status")).toHaveTextContent("Recording");
    await expect(canvas.getByRole("button", { name: "Stop hands-free" })).toBeEnabled();
    await expect(document.documentElement.scrollWidth).toBe(window.innerWidth);
  },
};

export const ReplySettings: StoryObj = {
  render: () => <main><ConversationSpeech provider={simulated} kind="message" status="Working"
    target="Send to global chat 1" text="" busy={false} disabled={false} dictate={() => {}} confirm={() => {}} /></main>,
  play: async ({ canvas, userEvent }) => {
    await userEvent.click(canvas.getByRole("button", { name: "Speech" }));
    await userEvent.click(canvas.getByText("Playback settings"));
    await expect(canvas.getByLabelText(/Announce increases/)).not.toBeChecked();
    await userEvent.click(canvas.getByLabelText(/Full replies/));
    await expect(canvas.getByLabelText(/Full replies/)).toBeChecked();
  },
};
