import { useState } from "react";
import type { Meta, StoryObj } from "@storybook/react-vite";
import { expect, fn } from "storybook/test";
import { idle } from "../test/voice";
import type { DeskState } from "./voice_desk";
import { VoiceText } from "./voice_text";
import "./voice_page.scss";

const sendTyped = fn();
const unlock = fn();

function Typed({ following }: Pick<DeskState, "following">) {
  const [draft, type] = useState("");
  return <VoiceText desk={{ type, sendTyped, unlock }} state={{ chat: idle, draft, following }} />;
}

export default { title: "Workspace/Voice text", component: Typed } satisfies Meta<typeof Typed>;

const name = { name: "Type to Review component" };

export const Live: StoryObj = {
  render: () => <Typed following="live" />,
  play: async ({ canvas, userEvent }) => {
    const send = canvas.getByRole("button", { name: "Send" });
    await userEvent.type(canvas.getByRole("textbox", name), "  ");
    await expect(send).toBeDisabled();
    await userEvent.type(canvas.getByRole("textbox", name), "Go on.");
    await userEvent.click(send);
    await expect(sendTyped).toHaveBeenCalledOnce();
    // The reply is read aloud only if this tap has let the page sound.
    await expect(unlock).toHaveBeenCalledOnce();
  },
};

export const Away: StoryObj = {
  render: () => <Typed following="reconnecting" />,
  play: async ({ canvas, userEvent }) => {
    await userEvent.type(canvas.getByRole("textbox", name), "Wait.");
    await expect(canvas.getByRole("button", { name: "Send" })).toBeDisabled();
    await expect(canvas.getByText(/once the conversation is connected again/)).toBeVisible();
  },
};
