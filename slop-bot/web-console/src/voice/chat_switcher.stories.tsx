import type { Meta, StoryObj } from "@storybook/react-vite";
import { expect } from "storybook/test";
import type { VoiceBench } from "../test/voice";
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
    await expect(await canvas.findByText(/^New conversation: Voice chat/)).toBeVisible();
    await expect(bench.chat.created[1]).toEqual(bench.chat.created[0]);
  },
};
