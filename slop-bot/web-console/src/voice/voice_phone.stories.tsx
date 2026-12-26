import type { Meta, StoryObj } from "@storybook/react-vite";
import { waitFor } from "storybook/test";
import { reply, said, type VoiceBench } from "../test/voice";
import { VoiceExample } from "../test/voice_example";
import { conversation, galaxy, parameters } from "../test/voice_setup";

// The Voice page at the size of a phone in the hand, opened over the network.
export default {
  title: "Workspace/Voice on a phone",
  parameters,
  globals: galaxy,
} satisfies Meta;

// Each story's own, made as it is shown and played by its play function.
let bench: VoiceBench;

type Play = NonNullable<StoryObj["play"]>;
type Canvas = Parameters<Play>[0]["canvas"];

const Page = ({ dark }: { dark?: boolean }) => <VoiceExample exposed dark={dark} set={conversation} made={made => { bench = made; }} />;
const story = (play: Play): StoryObj => ({ render: () => <Page />, play });
const inDark = (play: Play): StoryObj => ({ render: () => <Page dark />, play });

async function connected(canvas: Canvas) {
  await canvas.findByRole("button", { name: "Hold to talk" });
  bench.chat.give({ kind: "status", status: "live" });
  await bench.connect();
}

async function handsFree(canvas: Canvas) {
  await connected(canvas);
  const start = await canvas.findByRole("button", { name: "Start hands-free" });
  await waitFor(() => { if (start.matches(":disabled")) throw new Error("not yet"); });
  start.click();
  await bench.connect();
  bench.hear();
  await canvas.findByText("Listening");
}

const idle: Play = ({ canvas }) => connected(canvas);
export const Idle = story(idle);
export const DarkIdle = inDark(idle);

const listening: Play = async ({ canvas }) => {
  await handsFree(canvas);
  await bench.starts();
  for (let i = 0; i < 6; i++) bench.hear();
};
export const Listening = story(listening);
export const DarkListening = inDark(listening);

const speaking: Play = async ({ canvas }) => {
  await handsFree(canvas);
  await bench.utters("Go on.");
  bench.chat.update({}, [said("10", "Go on."), reply("11", "10", "Both findings are fixed.")]);
  await canvas.findByRole("button", { name: "Stop speaking" });
};
export const Speaking = story(speaking);
export const DarkSpeaking = inDark(speaking);

const muted: Play = async ({ canvas }) => {
  await handsFree(canvas);
  canvas.getByRole("button", { name: "Mute" }).click();
  await canvas.findByRole("button", { name: "Unmute" });
};
export const Muted = story(muted);
export const DarkMuted = inDark(muted);

const oneHeld: Play = async ({ canvas }) => {
  await handsFree(canvas);
  await bench.utters("Run the tests.", [], -26);
  await bench.utters("And the weather tomorrow will be fine, with a light breeze along the coast.", [], -44);
};
export const OneHeld = story(oneHeld);
export const DarkOneHeld = inDark(oneHeld);

const fourHeld: Play = async ({ canvas }) => {
  await handsFree(canvas);
  await bench.utters("Run the tests.", [], -26);
  await bench.utters("Then.", [{ words: "Then.", reason: "brief" }], -27);
  await bench.utters("Thank you.", [{ words: "Thank you.", reason: "made_up" }], -30);
  await bench.utters("Start talking.", [], -27);
  await bench.utters("And the weather tomorrow will be fine, with a light breeze along the coast.", [], -44);
};
export const FourHeld = story(fourHeld);
export const DarkFourHeld = inDark(fourHeld);

const question: Play = async ({ canvas }) => {
  await handsFree(canvas);
  await bench.utters("Merge ticket 7.", [{ words: "7", reason: "critical" }]);
  bench.sounds();
  await bench.endsQuestion();
  await waitFor(() => { if (!bench.isHeard()) throw new Error("not yet"); });
  await canvas.findByText("Listening for your answer");
};
export const QuestionOpen = story(question);
export const DarkQuestionOpen = inDark(question);

const notice: Play = async ({ canvas }) => {
  await handsFree(canvas);
  canvas.getByRole("button", { name: "No login" }).click();
};
export const NoticeOpen = story(notice);
export const DarkNoticeOpen = inDark(notice);

const heldOpen: Play = async context => {
  await fourHeld(context);
  (await context.canvas.findByRole("button", { name: "3 more not sent" })).click();
};
export const AllHeld = story(heldOpen);
export const DarkAllHeld = inDark(heldOpen);

const working: Play = async ({ canvas }) => {
  await handsFree(canvas);
  bench.chat.update({ working: true, turn: "12", queued: ["14"] }, [said("12", "And the tests?")]);
  await canvas.findByRole("button", { name: /^Cancel turn/ });
};
export const Working = story(working);

const holding: Play = async ({ canvas, userEvent }) => {
  await connected(canvas);
  canvas.getByRole("button", { name: "Hold to talk" }).focus();
  await userEvent.keyboard("[Space>]");
  await bench.settle();
  bench.hear();
};
export const Holding = story(holding);
