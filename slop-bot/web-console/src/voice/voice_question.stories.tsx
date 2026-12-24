import type { Meta, StoryObj } from "@storybook/react-vite";
import { QueryClientProvider } from "@tanstack/react-query";
import { useState } from "react";
import { expect, fn } from "storybook/test";
import { fixtureCache } from "../test/fixtures";
import type { Question } from "./outbox";
import { VoiceQuestion } from "./voice_question";
import "./voice_page.scss";

const chat = { id: "7", title: "Review component" };

function Asked({ question }: { question: Partial<Question> }) {
  const [cache] = useState(fixtureCache);
  const [text, revise] = useState(question.text ?? "Merge ticket 3.");
  return (
    <QueryClientProvider client={cache}>
      <VoiceQuestion question={{ key: 1, chat, doubts: [], why: "doubts", aloud: false, ...question, text }} revise={revise} answer={answer} forget={forget} />
    </QueryClientProvider>
  );
}

const answer = fn();
const forget = fn();

export default { title: "Workspace/Voice question", component: Asked } satisfies Meta<typeof Asked>;

const ask = (question: Partial<Question>, play?: StoryObj["play"]): StoryObj => ({ render: () => <Asked question={question} />, play });

export const NoSuchTicket: StoryObj = ask({ text: "Merge ticket 999.", doubts: [{ words: "999", reason: "critical" }] }, async ({ canvas, userEvent }) => {
  await expect(canvas.getByText("There is no ticket with this number.")).toBeVisible();
  await userEvent.click(canvas.getByRole("button", { name: "Discard" }));
  await expect(forget).toHaveBeenCalled();
  await userEvent.clear(canvas.getByRole("textbox"));
  await expect(canvas.getByRole("button", { name: "Send" })).toBeDisabled();
});

// Its number is GitHub's: a ticket with the same one is something else.
export const PullRequest: StoryObj = ask({ text: "Merge pull request 3.", doubts: [{ words: "3", reason: "critical" }] }, async ({ canvas }) => {
  await expect(canvas.queryByText(/Review sample component/)).toBeNull();
});

export const Moved: StoryObj = ask({ why: "moved", text: "Run the tests." }, async ({ canvas }) => {
  await expect(canvas.getByText(/You said it to “Review component”/)).toBeVisible();
});

export const Busy: StoryObj = ask({ why: "refused", reason: "busy" });
export const Changed: StoryObj = ask({ why: "refused", reason: "changed" });
export const Unknown: StoryObj = ask({ why: "unknown" });
export const NewSession: StoryObj = ask({ why: "continue" });
