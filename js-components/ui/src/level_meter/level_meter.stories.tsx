import type { Meta, StoryObj } from "@storybook/react-vite";
import LevelMeter from "./level_meter";

const meta: Meta<typeof LevelMeter> = {
  title: "components/LevelMeter",
  component: LevelMeter,
  args: { label: "Microphone level" },
};

export default meta;
type Story = StoryObj<typeof LevelMeter>;

export const Silent: Story = { args: { level: 0 } };
export const Speaking: Story = { args: { level: 0.6 } };
export const Loud: Story = { args: { level: 1 } };
