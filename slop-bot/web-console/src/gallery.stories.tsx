import { useState } from "react";
import { create } from "@bufbuild/protobuf";
import { QueryClientProvider } from "@tanstack/react-query";
import type { Meta, StoryObj } from "@storybook/react-vite";
import { expect, within } from "storybook/test";
import { MediaSchema } from "../../webapi/gen/slopbot/web/v1/media_pb";
import { Gallery } from "./gallery";
import { parameters, phone } from "./test/chat";
import { fixtureCache } from "./test/fixtures";

export default { title: "Chat/Results", parameters } satisfies Meta;

function Results() {
  const [cache] = useState(() => {
    const value = fixtureCache();
    const items = [1n, 2n].map(revision => create(MediaSchema, {
      ticket: "7", agent: "worker-7", displayName: "Report.md", repo: "sample", size: 30n, revision,
      id: String(revision), createdMs: 1800000000000n,
    }));
    value.setQueryData(["media", "7"], { pages: [{ items }], pageParams: [""] });
    value.setQueryData(["preview", "7", "1"], { type: "text", text: "## Review\n\nFirst **result**." });
    return value;
  });
  return <QueryClientProvider client={cache}><Gallery ticket="7" /></QueryClientProvider>;
}

export const Revisions: StoryObj = {
  render: () => <Results />,
  play: async ({ canvas, userEvent, canvasElement }) => {
    await userEvent.click(await canvas.findByText("Results"));
    const dialog = within(await within(canvasElement.ownerDocument.body).findByRole("dialog"));
    await userEvent.click(await dialog.findByText("Report.md · v1"));
    await expect(await dialog.findByRole("heading", { name: "Review" })).toBeVisible();
    await expect(dialog.getByRole("link", { name: "Download" })).toHaveAttribute("href", "/media/tickets/7/1/download");
  },
};

export const Phone: StoryObj = { ...Revisions, globals: phone };
