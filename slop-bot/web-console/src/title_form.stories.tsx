import type { Meta, StoryObj } from "@storybook/react-vite";
import Button from "@slop-factory/ui/button";
import { expect, fn } from "storybook/test";
import { phone, parameters } from "./test/voice_setup";
import { TitleForm } from "./title_form";

const save = fn();
const cancel = fn();

export default { title: "Workspace/Title form", parameters, beforeEach: () => { save.mockClear(); cancel.mockClear(); } } satisfies Meta;

export const Editing: StoryObj = {
  render: () => <TitleForm title="Review component" save={save} cancel={cancel}><Button type="submit">Save</Button></TitleForm>,
  play: async ({ canvas, userEvent }) => {
    const field = canvas.getByRole("textbox", { name: "Conversation title" });
    await expect(field).toHaveFocus();
    await userEvent.clear(field);
    await userEvent.keyboard("   {Enter}");
    await expect(save).not.toHaveBeenCalled();
    await userEvent.keyboard("Mars {Enter}");
    await expect(save).toHaveBeenCalledWith("Mars");
    await userEvent.keyboard("{Escape}");
    await expect(cancel).toHaveBeenCalledOnce();
  },
};
export const MobileEditing: StoryObj = { ...Editing, globals: phone };
