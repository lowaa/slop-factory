import { useState } from "react";
import { create } from "@bufbuild/protobuf";
import { Code, ConnectError } from "@connectrpc/connect";
import { QueryClientProvider } from "@tanstack/react-query";
import type { Meta, StoryObj } from "@storybook/react-vite";
import { expect, fn } from "storybook/test";
import {
  PreviewShareResponseSchema, ShareTicketResponseSchema, UnshareTicketResponseSchema, type PreviewShareRequest,
} from "../../webapi/gen/slopbot/web/v1/management_pb";
import { TicketSchema } from "../../webapi/gen/slopbot/web/v1/web_pb";
import { Connected } from "./queries";
import { SharedAs, Sharing } from "./sharing";
import { fixtureCache } from "./test/fixtures";

const preview = create(PreviewShareResponseSchema, {
  project: "example/sample", title: "Navigation links lack contrast", approval: "seen",
  body: "The links are hard to read in the dark theme.\u202e\n\n<!-- 5d41402abc4b2a76b9719d91 -->",
  comment: "<!-- status-of-this-issue -->\n**Status:** Being worked on.\n\nThis comment is kept up to date.",
  notes: ["GitHub notifies the people it names: @helper."],
});

const previewShare = fn(async (r: Partial<PreviewShareRequest>) => {
  if (!r.privateRepo) throw new ConnectError("The ticket's repository is private.", Code.FailedPrecondition);
  return preview;
});
const shareTicket = fn(async () => create(ShareTicketResponseSchema));
const unshareTicket = fn(async () => create(UnshareTicketResponseSchema));
const api = { previewShare, shareTicket, unshareTicket } as unknown as Parameters<typeof Sharing>[0]["api"];

const shared = { project: "example/sample", issue: 12n, url: "https://github.com/example/sample/issues/12" };

function Panel({ ticket, theme }: { ticket: Parameters<typeof Sharing>[0]["ticket"]; theme?: string }) {
  const [cache] = useState(fixtureCache);
  return (
    <QueryClientProvider client={cache}>
      <Connected value>
        <div className="detail work" data-theme={theme}>
          <SharedAs share={ticket.share} />
          <Sharing ticket={ticket} api={api} />
        </div>
      </Connected>
    </QueryClientProvider>
  );
}

export default { title: "Workspace/Sharing" } satisfies Meta;

export const Off: StoryObj = {
  render: () => <Panel ticket={create(TicketSchema, { id: "4", version: "1" })} />,
  play: async ({ canvas, userEvent }) => {
    await userEvent.click(canvas.getByRole("button", { name: "Share on GitHub · Off" }));
    const publish = canvas.getByRole("button", { name: "Publish" });
    await expect(publish).toBeDisabled();
    await userEvent.click(canvas.getByRole("button", { name: "Show what will be published" }));
    await expect(await canvas.findByRole("alert")).toHaveTextContent("repository is private");
    await expect(publish).toBeDisabled();

    await userEvent.click(canvas.getByLabelText("Share even if the repository is private"));
    await userEvent.click(canvas.getByRole("button", { name: "Show what will be published" }));
    await expect(await canvas.findByText(/hard to read in the dark theme/)).toBeVisible();
    await expect(canvas.getByText(/dark theme\.<U\+202E>/)).toBeVisible();
    await expect(canvas.getByText(/@helper/)).toBeVisible();
    await expect(publish).toBeEnabled();

    // Another request is another text to approve.
    await userEvent.type(canvas.getByLabelText("Existing issue number"), "12");
    await expect(publish).toBeDisabled();
    await userEvent.click(canvas.getByRole("button", { name: "Show what will be published" }));
    await userEvent.click(await canvas.findByRole("button", { name: "Publish" }));
    await expect(shareTicket).toHaveBeenLastCalledWith({ id: "4", issue: 12n, privateRepo: true, approval: "seen" });
  },
};

export const On: StoryObj = {
  render: () => <Panel theme="dark" ticket={create(TicketSchema, { id: "5", version: "1", share: shared })} />,
  play: async ({ canvas, userEvent }) => {
    await expect(canvas.getByRole("link", { name: "example/sample #12" })).toHaveAttribute("href", shared.url);
    await userEvent.click(canvas.getByRole("button", { name: "Share on GitHub · On" }));
    await userEvent.click(canvas.getByRole("button", { name: "Stop sharing" }));
    await expect(unshareTicket).toHaveBeenLastCalledWith({ id: "5" });
  },
};

export const Waiting: StoryObj = {
  render: () => <Panel ticket={create(TicketSchema, { id: "6", version: "1", share: { project: "example/sample", behind: true, elsewhere: true } })} />,
  play: async ({ canvas }) => {
    await expect(canvas.getByText(/still to be made.*Another machine.*tried again/)).toBeVisible();
  },
};
