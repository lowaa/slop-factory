import type { Meta, StoryObj } from "@storybook/react-vite";
import { expect, waitFor } from "storybook/test";
import type { Connection } from "../model";
import { reply, said, type VoiceBench } from "../test/voice";
import { VoiceExample } from "../test/voice_example";
import { conversation, galaxy, parameters, shortPhone } from "../test/voice_setup";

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

interface PageProps {
  dark?: boolean;
  connection?: Partial<Connection>;
}

const Page = ({ dark, connection }: PageProps) => <VoiceExample connection={{ exposed: true, ...connection }} dark={dark} set={conversation} made={made => { bench = made; }} />;
const story = (play: Play, connection?: PageProps["connection"]): StoryObj => ({ render: () => <Page connection={connection} />, play });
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

const height = (element: HTMLElement) => element.getBoundingClientRect().height;
const messages = (canvas: Canvas) => canvas.getByRole("region", { name: "Conversation" });

// Nothing is past the screen's edge or over the messages, and each button is
// large enough for a finger.
async function fits(canvas: Canvas) {
  await expect(document.documentElement.scrollHeight).toBeLessThanOrEqual(window.innerHeight);
  await expect(document.documentElement.scrollWidth).toBeLessThanOrEqual(window.innerWidth);
  const controls = canvas.getByRole("region", { name: "Talk" });
  const { top, bottom } = controls.getBoundingClientRect();
  await expect(bottom).toBeLessThanOrEqual(window.innerHeight);
  await expect(controls.scrollHeight).toBeLessThanOrEqual(controls.clientHeight);
  await expect(messages(canvas).parentElement!.getBoundingClientRect().bottom).toBeLessThanOrEqual(top);
  for (const button of [canvas.getByRole("button", { name: "No login" }), ...controls.querySelectorAll("button")]) {
    const box = button.getBoundingClientRect();
    await expect(Math.min(box.width, box.height)).toBeGreaterThanOrEqual(44); // oxlint-disable-line no-await-in-loop -- each in turn
  }
}

async function roomy(canvas: Canvas) {
  await fits(canvas);
  await expect(height(messages(canvas))).toBeGreaterThanOrEqual(window.innerHeight / 2);
}

const idle: Play = async ({ canvas }) => {
  await connected(canvas);
  await roomy(canvas);
  await expect(canvas.getByText("Connected")).toBeInTheDocument();
};
export const Idle = story(idle);
export const DarkIdle = inDark(idle);

const listening: Play = async ({ canvas }) => {
  await handsFree(canvas);
  await bench.starts();
  for (let i = 0; i < 6; i++) bench.hear();
  await canvas.findByText("Hearing you");
  await roomy(canvas);
};
export const Listening = story(listening);
export const DarkListening = inDark(listening);

const speaking: Play = async ({ canvas }) => {
  await handsFree(canvas);
  await bench.utters("Go on.");
  bench.chat.update({}, [said("10", "Go on."), reply("11", "10", "Both findings are fixed.")]);
  await canvas.findByRole("button", { name: "Stop speaking" });
  await expect(canvas.getByText("Speaking")).toBeVisible();
  await roomy(canvas);
};
export const Speaking = story(speaking);
export const DarkSpeaking = inDark(speaking);

const muted: Play = async ({ canvas }) => {
  await handsFree(canvas);
  canvas.getByRole("button", { name: "Mute" }).click();
  await canvas.findByRole("button", { name: "Unmute" });
  await expect(canvas.getByText("Muted")).toBeVisible();
  await expect(canvas.getByText("Muted. The microphone is off.")).toBeInTheDocument();
  await expect(canvas.queryByRole("meter")).toBeNull();
  await expect(bench.microphones).toBe(0);
  await expect(bench.isHeard()).toBe(false);
  await roomy(canvas);
};
export const Muted = story(muted);
export const Unmuted = story(async context => {
  await muted(context);
  const { canvas } = context;
  canvas.getByRole("button", { name: "Unmute" }).click();
  await canvas.findByRole("button", { name: "Mute" });
  await waitFor(() => expect(bench.microphones).toBe(1));
  await waitFor(() => expect(bench.isHeard()).toBe(true));
  await expect(await canvas.findByRole("meter", { name: "Microphone level" })).toBeVisible();
});
export const DarkMuted = inDark(muted);

const oneHeld: Play = async ({ canvas }) => {
  await handsFree(canvas);
  await bench.utters("Run the tests.", [], -26);
  await bench.utters("And the weather tomorrow will be fine, with a light breeze along the coast.", [], -44);
  await canvas.findByText(/Quieter than usual/);
  await roomy(canvas);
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
  await canvas.findByRole("button", { name: "3 more not sent" });
  await expect(canvas.getAllByRole("button", { name: /^Send/ })).toHaveLength(1);
};
// Each press is for the words that are shown, and the ones before them follow.
export const FourHeld = story(async context => {
  await fourHeld(context);
  const { canvas } = context;
  await roomy(canvas);
  const press = async (name: string | RegExp) => {
    await waitFor(() => expect(canvas.getByRole("button", { name })).toHaveAttribute("aria-disabled", "false"));
    canvas.getByRole("button", { name }).click();
  };
  await press(/^Dismiss “And the weather/);
  await press("Send “Start talking.”");
  await canvas.findByRole("button", { name: "Dismiss “Thank you.”" });
  await waitFor(() => expect(bench.chat.sent.map(({ text }) => text)).toEqual(["Run the tests.", "Start talking."]));
  await expect(bench.state.held.map(({ text }) => text)).toEqual(["Then.", "Thank you."]);
});
export const DarkFourHeld = inDark(fourHeld);

const question: Play = async ({ canvas }) => {
  await handsFree(canvas);
  await bench.utters("Merge ticket 7.", [{ words: "7", reason: "critical" }]);
  bench.sounds();
  await bench.endsQuestion();
  await waitFor(() => { if (!bench.isHeard()) throw new Error("not yet"); });
  await canvas.findByText("Listening for your answer");
  await fits(canvas);
};
export const QuestionOpen = story(question);
export const DarkQuestionOpen = inDark(question);

const notice: Play = async ({ canvas }) => {
  await handsFree(canvas);
  canvas.getByRole("button", { name: "No login" }).click();
  await waitFor(() => expect(document.querySelector("[popover]:popover-open")).toHaveTextContent(/developer access/));
  await roomy(canvas);
};
export const NoticeOpen = story(notice);
export const DarkNoticeOpen = inDark(notice);

const heldOpen: Play = async context => {
  await fourHeld(context);
  (await context.canvas.findByRole("button", { name: "3 more not sent" })).click();
  await context.canvas.findByRole("button", { name: "Show only the newest" });
  await fits(context.canvas);
};
export const AllHeld = story(heldOpen);
export const DarkAllHeld = inDark(heldOpen);

// All go at once, and can still be sent from the settings.
export const DismissAll = story(async context => {
  await heldOpen(context);
  const { canvas } = context;
  const all = canvas.getByRole("button", { name: "Dismiss all" });
  all.click();
  await expect(bench.state.held).toHaveLength(4);
  await waitFor(() => expect(all).toHaveAttribute("aria-disabled", "false"));
  all.click();
  await waitFor(() => expect(bench.state.held).toEqual([]));
  await expect(bench.state.unsent).toHaveLength(4);
  await roomy(canvas);
});

// "Cancel" may have been for the turn that had just ended.
const clearing: Play = async ({ canvas }) => {
  await handsFree(canvas);
  await bench.utters("Then.", [{ words: "Then.", reason: "brief" }]);
  bench.chat.update({ working: true, turn: "10" });
  bench.chat.update({ working: false, turn: undefined });
  await bench.utters("Cancel.");
  await canvas.findByRole("heading", { name: "Clear this?" }, { timeout: 3000 });
  await fits(canvas);
};
export const AskedToClear = story(async context => {
  await clearing(context);
  context.canvas.getByRole("button", { name: "Clear" }).click();
  await waitFor(() => expect(bench.state.held).toEqual([]));
  await expect(bench.state.unsent.map(({ text }) => text)).toEqual(["Then."]);
});
export const ClearOpen = story(clearing);
export const DarkClearOpen = inDark(clearing);

const notSent: Play = async context => {
  await fourHeld(context);
  const { canvas } = context;
  bench.desk.dropHeldWords(bench.state.held[1].key, true);
  (await canvas.findByRole("button", { name: "1 more not sent" })).click();
  const earlier = await canvas.findByRole("link", { name: "2 from before, not sent" });
  await fits(canvas);
  earlier.click();
  await canvas.findByRole("heading", { name: "Not sent" });
  await expect(canvas.getAllByRole("listitem").map(item => item.textContent)).toEqual([
    "“Thank you.” Sometimes written down when nobody said it.", "“Then.” Too short to be sure of.",
  ]);
  await expect(document.documentElement.scrollWidth).toBeLessThanOrEqual(window.innerWidth);
  const send = canvas.getByRole("button", { name: "Send “Then.”" }).getBoundingClientRect();
  await expect(Math.min(send.width, send.height)).toBeGreaterThanOrEqual(44);
};
export const NotSent = story(notSent);
export const DarkNotSent = inDark(notSent);
export const SentAfterAll = story(async context => {
  await notSent(context);
  const { canvas } = context;
  canvas.getByRole("button", { name: "Send “Then.”" }).click();
  await waitFor(() => expect(bench.chat.sent.map(({ text }) => text)).toEqual(["Run the tests.", "Then."]));
  await waitFor(() => expect(canvas.queryByRole("button", { name: "Send “Then.”" })).toBeNull());
});

const cleared: Play = async ({ canvas }) => {
  await handsFree(canvas);
  await bench.utters("Then.", [{ words: "Then.", reason: "brief" }]);
  await bench.utters("And so.", [{ words: "And so.", reason: "brief" }]);
  await bench.utters("Dismiss that.");
  await waitFor(() => expect(canvas.getByText("Cleared.")).toBeVisible(), { timeout: 3000 });
  await canvas.findByText(/“Then.”/);
  await roomy(canvas);
};
export const Cleared = story(cleared);

const sendingHeld: Play = async context => {
  await fourHeld(context);
  const { canvas } = context;
  await bench.utters("Send that.", [], -27);
  await canvas.findByRole("heading", { name: "Send this?" }, { timeout: 3000 });
  await expect(canvas.getAllByText(/And the weather/)).toHaveLength(1);
  await expect(canvas.queryByRole("button", { name: /not sent$/ })).toBeNull();
  await fits(canvas);
};
export const SendingHeld = story(sendingHeld);
export const DarkSendingHeld = inDark(sendingHeld);
export const ShortSendingHeld: StoryObj = { ...story(sendingHeld), globals: shortPhone };

const working: Play = async ({ canvas }) => {
  await handsFree(canvas);
  bench.chat.update({ working: true, turn: "12", queued: ["14"] }, [said("12", "And the tests?")]);
  await canvas.findByRole("button", { name: /^Cancel turn/ });
  await roomy(canvas);
};
export const Working = story(working);

const holding: Play = async ({ canvas, userEvent }) => {
  await connected(canvas);
  canvas.getByRole("button", { name: "Hold to talk" }).focus();
  await userEvent.keyboard("[Space>]");
  await bench.settle();
  bench.hear();
  await canvas.findByText("Listening");
  await roomy(canvas);
};
export const Holding = story(holding);

const reconnecting: Play = async ({ canvas }) => {
  await handsFree(canvas);
  bench.chat.give({ kind: "status", status: "reconnecting" });
  await canvas.findByText(/· Reconnecting/);
  await expect(canvas.getByText("Reconnecting…")).toBeVisible();
  await roomy(canvas);
};
export const Reconnecting = story(reconnecting, { state: "disconnected" });

// The most there can be at once, on a screen that the browser's bars have cut.
const everything: Play = async context => {
  await heldOpen(context);
  const { canvas } = context;
  await bench.utters("Merge ticket 7.", [{ words: "7", reason: "critical" }]);
  await canvas.findByRole("heading", { name: "Is this right?" });
  await fits(canvas);
};
export const ShortWithEverything: StoryObj = { ...story(everything), globals: shortPhone };
export const ShortWithAllHeld: StoryObj = { ...story(heldOpen), globals: shortPhone };
