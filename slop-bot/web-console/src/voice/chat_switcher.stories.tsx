import type { Meta, StoryObj } from "@storybook/react-vite";
import { expect, waitFor } from "storybook/test";
import { said, type VoiceBench } from "../test/voice";
import { VoiceExample, type VoiceExampleProps } from "../test/voice_example";
import { others, parameters, phone } from "../test/voice_setup";
import { VoiceChatError } from "./voice_chat";

export default { title: "Workspace/Voice conversations", parameters } satisfies Meta;

let bench: VoiceBench;

const Page = (props: VoiceExampleProps) => <VoiceExample {...props} made={made => { bench = made; }} />;

const list: StoryObj["play"] = async ({ canvas }) => {
  await expect(await canvas.findByRole("link", { name: /Slop Factory review/ })).toBeVisible();
  await expect(canvas.getByRole("button", { name: "New conversation" })).toBeVisible();
};
const listed = (dark: boolean): StoryObj => ({ render: () => <Page dark={dark} path="/?view=voice&chat=7&panel=history" set={others} />, play: list });
export const List: StoryObj = listed(false);
export const MobileList: StoryObj = { ...listed(false), globals: phone };
export const DarkList: StoryObj = listed(true);
export const MobileDarkList: StoryObj = { ...listed(true), globals: phone };

// Asked for aloud, hands-free.
const chosenFrom: VoiceExampleProps["set"] = b => {
  for (const [id, title] of [["8", "Garden plans"], ["9", "Tax return"], ["10", "Sourdough"], ["11", "Holiday in Norway"], ["12", "Bike repair"], ["13", "Garden shed"]]) b.chat.add({ id, title });
};
const asks: StoryObj["play"] = async ({ canvas, userEvent }) => {
  await expect(await canvas.findByRole("button", { name: "Hold to talk" })).toBeVisible();
  bench.chat.give({ kind: "status", status: "live" });
  await bench.connect();
  await userEvent.click(await canvas.findByRole("button", { name: "Start hands-free" }));
  await bench.connect();
  await waitFor(() => expect(bench.microphones).toBe(1));
  bench.hear();
  await bench.utters("Switch chats.");
  await expect(await canvas.findByRole("heading", { name: "Which conversation?" })).toHaveFocus();
  await expect(bench.announced).toEqual(["Which chat? First, Garden plans. Second, Tax return. Third, Sourdough."]);
  bench.hasNoLag();
  bench.sounds();
  await bench.endsQuestion();
  await waitFor(() => expect(bench.isHeard()).toBe(true));
  await expect(await canvas.findByText("Listening for your answer")).toBeInTheDocument();
  await expect(canvas.getByText("Your answer?")).toBeVisible();
  await expect(await canvas.findByRole("link", { name: /^Holiday in Norway/ })).toBeVisible();
  // What the question offers isn't listed twice.
  await expect(canvas.queryByRole("link", { name: /^Garden plans/ })).toBeNull();
  // The microphone is in view, however long the list is.
  await expect(canvas.getByRole("button", { name: "Mute" }).getBoundingClientRect().bottom).toBeLessThanOrEqual(innerHeight);
};
const chosen = (dark: boolean): StoryObj => ({ render: () => <Page dark={dark} set={chosenFrom} />, play: asks });
export const AsksWhich: StoryObj = chosen(false);
export const MobileAsksWhich: StoryObj = { ...chosen(false), globals: phone };
export const MobileDarkAsksWhich: StoryObj = { ...chosen(true), globals: phone };

export const MobileAnsweredByName: StoryObj = { ...chosen(false), globals: phone, play: async context => {
  await asks(context);
  const { canvas } = context;
  await bench.utters("Holiday in Norway.");
  await expect(await canvas.findByRole("link", { name: "Holiday in Norway. Change conversation" })).toBeVisible();
  await expect(canvas.queryByRole("heading", { name: "Conversations" })).toBeNull();
} };

export const MobileAskedAgain: StoryObj = { ...chosen(false), globals: phone, play: async context => {
  await asks(context);
  const { canvas } = context;
  await bench.utters("Run the tests.");
  await expect(await canvas.findByText(/^That sounded like “Run the tests.”/)).toBeVisible();
  await expect(bench.chat.sent).toEqual([]);
} };

export const MobileCancelled: StoryObj = { ...chosen(false), globals: phone, play: async context => {
  await asks(context);
  const { canvas } = context;
  await bench.utters("Cancel.");
  await expect(await canvas.findByRole("link", { name: "Review component. Change conversation" })).toBeVisible();
  await expect(canvas.queryByRole("heading", { name: "Which conversation?" })).toBeNull();
  await waitFor(() => expect(bench.isHeard()).toBe(true));
} };

const renamesOne: StoryObj["play"] = async ({ canvas, userEvent }) => {
  await userEvent.click(await canvas.findByRole("button", { name: "Rename Slop Voice planning" }));
  await userEvent.clear(canvas.getByRole("textbox", { name: "Conversation title" }));
  await userEvent.keyboard("Mars{Enter}");
  await expect(await canvas.findByRole("link", { name: /^Mars/ })).toBeVisible();
  await expect(canvas.getByText("Slop Voice planning is now called Mars.")).toBeVisible();
  await expect(canvas.getByRole("button", { name: "Rename Mars" })).toHaveFocus();
  await userEvent.click(canvas.getByRole("button", { name: "Undo the new name" }));
  await expect(await canvas.findByRole("link", { name: /^Slop Voice planning/ })).toBeVisible();
};
export const RenamingOne: StoryObj = { ...listed(false), play: renamesOne };
export const MobileRenamingOne: StoryObj = { ...RenamingOne, globals: phone };

export const MoreOptions: StoryObj = {
  render: () => <Page path="/?view=voice&chat=7&panel=new" />,
  play: async ({ canvas, userEvent }) => {
    await expect(await canvas.findByRole("combobox", { name: "Harness" })).toBeVisible();
    await userEvent.click(canvas.getByRole("link", { name: "Back to talking" }));
    await expect(await canvas.findByRole("button", { name: "Hold to talk" })).toBeVisible();
  },
};
export const MobileMoreOptions: StoryObj = { ...MoreOptions, globals: phone };

export const UnconfirmedNew: StoryObj = {
  render: () => <Page path="/?view=voice&chat=7&panel=history" set={b => { b.chat.creations = [() => Promise.reject(new VoiceChatError("unknown", "unreachable"))]; }} />,
  play: async ({ canvas, userEvent }) => {
    await userEvent.click(await canvas.findByRole("button", { name: "New conversation" }));
    await expect(await canvas.findByRole("heading", { name: "Couldn’t confirm that was made" })).toBeVisible();
    await userEvent.click(canvas.getByRole("button", { name: "Try again" }));
    await expect(await canvas.findByText("New conversation: New chat.")).toBeVisible();
    await expect(bench.chat.created[1]).toEqual(bench.chat.created[0]);
  },
};

// Some of the conversations have only the time they were made for a name.
const timed: VoiceExampleProps["set"] = b => {
  const add = (id: string, day: number, text: string) => {
    const made = new Date(2026, 11, day, 12, 5).toISOString();
    b.chat.add({ id, title: `Voice chat, ${day} December at 12:05 pm`, unnamed: true, created: made, activity: made });
    b.chat.snapshots[id].messages = [said("1", text)];
  };
  add("8", 27, "Tell me about Mars");
  add("9", 26, "Can you help me plan a birthday party for my daughter?");
  add("10", 25, "How do I get my sourdough to rise?");
  add("11", 24, "Hello, can you hear me?");
};
const named: StoryObj["play"] = async ({ canvas }) => {
  for (const name of [/^Mars/, /^Birthday party/, /^Sourdough/, /^Voice chat, 24 December/]) await expect(await canvas.findByRole("link", { name })).toBeVisible(); // oxlint-disable-line no-await-in-loop -- in the order shown
  await expect(canvas.getByRole("link", { name: /^Mars/ })).toHaveTextContent(/2026/);
};
export const NamedAfterwards: StoryObj = { render: () => <Page path="/?view=voice&chat=7&panel=history" set={timed} />, play: named };
export const MobileNamedAfterwards: StoryObj = { ...NamedAfterwards, globals: phone };
export const DarkNamedAfterwards: StoryObj = { ...NamedAfterwards, render: () => <Page dark path="/?view=voice&chat=7&panel=history" set={timed} /> };
export const MobileDarkNamedAfterwards: StoryObj = { ...DarkNamedAfterwards, globals: phone };
