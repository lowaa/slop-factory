import type { Meta, StoryObj } from "@storybook/react-vite";
import { expect } from "storybook/test";
import { Example } from "./test/example";
import { busy } from "./test/fixtures";

export default { title: "Workspace/Waiting tickets" } satisfies Meta;

const connected = { state: "connected", snapshot: busy } as const;

export const CancelsAPrerequisite: StoryObj = {
  render: () => <Example path="/?view=work&ticket=4" initial={connected} />,
  play: async ({ canvas, userEvent }) => {
    await userEvent.click(await canvas.findByRole("button", { name: "Edit ticket" }));
    await expect(canvas.queryByLabelText("What the waiting tickets do")).toBeNull();
    await userEvent.selectOptions(canvas.getByLabelText("Status"), "cancelled");
    await expect(canvas.getByText(/a cancelled ticket still blocks/)).toHaveTextContent("#5");
    await expect(canvas.getByText(/a cancelled ticket still blocks/)).not.toHaveTextContent("#6");
    await userEvent.selectOptions(canvas.getByLabelText("What the waiting tickets do"), "Lift this blocker only");
    await expect(canvas.queryByLabelText("Replacement ID")).toBeNull();
  },
};
