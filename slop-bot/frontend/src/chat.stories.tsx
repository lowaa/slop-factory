import type { Meta, StoryObj } from "@storybook/react-vite";
import { expect } from "storybook/test";
import { ChatContext } from "./chat";
import { Example } from "./test/example";
import { options, parameters, phone, running } from "./test/chat";

export default { title: "Chat/Context", parameters } satisfies Meta;

export const Ticket: StoryObj = {
  render: () => <Example initial={{ state: "connected", chat: (
    <div className="chat"><ChatContext chat={running} options={options} /></div>
  ) }} />,
  play: async ({ canvas, userEvent }) => {
    await userEvent.click(await canvas.findByText("Review component"));
    await expect(canvas.getByRole("button", { name: "Archive" })).toBeDisabled();
    await expect(canvas.getByLabelText("Conversation title")).toHaveValue("Review component");
    await expect(canvas.getByRole("link", { name: /Details/ })).toHaveAttribute("href", expect.stringContaining("ticket=7"));
  },
};

export const Phone: StoryObj = { ...Ticket, globals: phone };
