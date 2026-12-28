import type { Meta, StoryObj } from "@storybook/react-vite";
import { expect } from "storybook/test";
import { idle, VoiceBench } from "../test/voice";
import { HandsFreeBar } from "./hands_free_bar";
import type { DeskState } from "./voice_desk";

export default { title: "Workspace/Hands-free bar" } satisfies Meta;

const { desk } = new VoiceBench();
const listening: DeskState = { ...desk.state.snapshot(), chat: idle, talk: "listening", hands: { muted: false, hearing: false } };
const deafened = { ...listening.personal, settings: { ...listening.personal.settings, sensitivity: "off" as const } };

// What each shows beside the microphone, and whether that shows a level.
const bar = (change: Partial<DeskState>, word: string, level: boolean): StoryObj => ({
  render: () => <HandsFreeBar desk={desk} state={{ ...listening, ...change }} status="All of it" />,
  play: async ({ canvas, canvasElement }) => {
    await expect(canvas.getByRole("status")).toHaveTextContent("All of it");
    await expect(canvasElement.querySelector(".hands-free-word")!.textContent).toBe(word);
    await expect(canvas.queryAllByRole("meter")).toHaveLength(level ? 1 : 0);
  },
});

export const Listening = bar({}, "", true);
export const HearingYou = bar({ hands: { muted: false, hearing: true }, transcribing: true }, "", true);
export const Muted = bar({ hands: { muted: true, hearing: false }, talk: "off", speaking: true }, "Muted", false);
export const Starting = bar({ talk: "opening" }, "Starting…", false);
export const Asking = bar({ talk: "paused", speaking: true }, "Asking, not listening", false);
export const AskingStoppable = bar({ speaking: true, command: { key: 1, chat: idle, text: "", doubts: [], aloud: true, ask: { kind: "which", name: "", choices: [], more: false } } }, "“Stop” only", true);
export const OnScreen = bar({ talk: "off", doubtfulCancel: { chat: idle, turn: "1", why: "misheard", aloud: false, elsewhere: false } }, "Answer on screen", false);
export const Speaking = bar({ speaking: true }, "Speaking", true);
export const NotInterruptible = bar({ speaking: true, personal: deafened }, "Speaking, not listening", false);
export const WritingDown = bar({ transcribing: true }, "Writing…", true);
export const Working = bar({ chat: { ...idle, working: true } }, "Working…", true);
