import type { Meta, StoryObj } from "@storybook/react-vite";
import { expect } from "storybook/test";
import { Transcript } from "./transcript";
import { batch } from "./test/transcript";
import type { TranscriptSource } from "./transcript_reader";

const source: TranscriptSource = {
  async page() {
    const page = batch(5n, ["Show the results", "**Checking** the report.", "", "Missing entry", ""], true);
    page.entries[0].kind = "user";
    Object.assign(page.entries[2], { kind: "tool_call", tool: "read" });
    Object.assign(page.entries[3], { kind: "tool_result", tool: "read", isError: true, truncated: true });
    Object.assign(page.entries[4], { kind: "usage", inputTokens: 205n, outputTokens: 113n });
    return page;
  },
  follow() { throw new Error("Ended"); },
};

export default { title: "Workspace/Transcript", component: Transcript } satisfies Meta<typeof Transcript>;

export const Output: StoryObj<typeof Transcript> = {
  args: { source, id: "worker" },
  play: async ({ canvas, userEvent }) => {
    const summary = await canvas.findByText("Output (truncated)");
    await userEvent.click(summary);
    await expect(canvas.getByText("Missing entry")).toBeVisible();
    await expect(canvas.getByText("Checking").tagName).toBe("STRONG");
  },
};

export const Following: StoryObj<typeof Transcript> = {
  args: {
    id: "worker", source: {
      async page() { return batch(2n, ["Running the test suite.", "Two checks passed so far."]); },
      async *follow(signal, after) {
        yield batch(after.position, []);
        await new Promise(resolve => signal.addEventListener("abort", resolve));
      },
    },
  },
  play: async ({ canvas, userEvent }) => {
    await userEvent.click(await canvas.findByRole("button", { name: "Pause" }));
    await canvas.findByText("Follow paused");
    await userEvent.click(canvas.getByRole("button", { name: "Jump to latest" }));
    await canvas.findByText("Live");
  },
};
