import { useState } from "react";
import type { Meta, StoryObj } from "@storybook/react-vite";
import { expect } from "storybook/test";
import { Choose } from "./choose";

const names = { short: "Short", long: "A choice whose name is far too long to fit on one line of a phone" };

function Example() {
  const [value, setValue] = useState<keyof typeof names>("short");
  return <Choose label="Length" value={value} names={names} order={["short", "long"]} change={setValue} hint="What it is for." />;
}

export default { title: "Workspace/Voice choice", component: Example } satisfies Meta<typeof Example>;

export const Choice: StoryObj = {
  play: async ({ canvas, userEvent }) => {
    const select = canvas.getByRole("combobox", { name: "Length" });
    await expect(select).toHaveAccessibleDescription("What it is for.");
    await userEvent.selectOptions(select, "long");
    await expect(select).toHaveValue("long");
    await expect(select.getBoundingClientRect().height).toBeGreaterThanOrEqual(44);
  },
};
