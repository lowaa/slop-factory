import { create } from "@bufbuild/protobuf";
import { act, fireEvent, render, screen } from "@testing-library/react";
import { QueryClientProvider } from "@tanstack/react-query";
import { afterEach, expect, it, vi } from "vitest";
import { SendPromptResponseSchema } from "../../webapi/gen/slopbot/web/v1/chat_pb";
import { MediaSchema } from "../../webapi/gen/slopbot/web/v1/media_pb";
import { ChatMemory, Draft } from "./chat_draft";
import { Composer } from "./composer";
import { Preview } from "./preview";
import { csvRows } from "./preview_data";
import { chats, createCache } from "./queries";
import { running } from "./test/chat";

afterEach(() => vi.restoreAllMocks());

it("tracks pasted and dropped files in selection order through cancellation and both kinds of retry", async () => {
  const requests: XMLHttpRequest[] = [];
  vi.spyOn(XMLHttpRequest.prototype, "send").mockImplementation(function (this: XMLHttpRequest) {
    requests.push(this);
  });
  const send = vi.spyOn(chats, "sendPrompt").mockRejectedValueOnce(new Error()).mockResolvedValue(create(SendPromptResponseSchema));
  function complete(index: number, id: string) {
    const request = requests[index];
    Object.defineProperties(request, {
      status: { value: 201 }, responseText: { value: JSON.stringify({ id, displayName: id }) },
    });
    act(() => { request.dispatchEvent(new Event("load")); });
  }
  const draft = new Draft(7n);
  render(<Composer draft={draft} chat={running} connected continuation={false} queueLimit={4} refresh={vi.fn()} />);
  const field = screen.getByRole("textbox");
  fireEvent.paste(field, { clipboardData: { files: [new File(["a"], "one")] } });
  act(() => {
    requests[0].upload.dispatchEvent(new ProgressEvent("progress", { lengthComputable: true, loaded: 5, total: 10 }));
  });
  expect(screen.getByRole<HTMLProgressElement>("progressbar").value).toBe(50);
  const cancel = vi.spyOn(requests[0], "abort").mockImplementation(() => { requests[0].dispatchEvent(new Event("abort")); });
  fireEvent.click(screen.getByText("Cancel upload"));
  expect(cancel).toHaveBeenCalledOnce();
  fireEvent.click(screen.getByText("Retry upload"));
  fireEvent.drop(field, { dataTransfer: { files: [new File(["b"], "two")] } });
  complete(2, "second");
  expect(draft.ready()).toBe(false);
  complete(1, "first");
  await act(async () => { fireEvent.click(screen.getByText("Queue")); });
  expect(send.mock.calls[0][0]).toMatchObject({ artifacts: [{ revisionId: "first", ticket: "" }, { revisionId: "second", ticket: "" }] });
  await act(async () => { fireEvent.click(screen.getByText("Retry")); });
  expect(send.mock.calls[1][0]).toEqual(send.mock.calls[0][0]);
  expect(draft.snapshot().inputs).toEqual([]);
});

it("keeps ticket evidence attached only to the discussion prompt that selected it", async () => {
  const memory = new ChatMemory();
  const draft = memory.forChat(7n, "5");
  draft.attach(create(MediaSchema, { ticket: "7", id: "first", revision: 1n }));
  expect(memory.forChat(7n).snapshot().inputs).toEqual([]);
  expect(memory.forChat(7n, "6").snapshot().inputs).toEqual([]);
  const send = vi.spyOn(chats, "sendPrompt").mockResolvedValue(create(SendPromptResponseSchema));
  render(<Composer draft={draft} chat={running} connected context="Question 5" continuation={false} queueLimit={4} refresh={vi.fn()} />);
  await act(async () => { fireEvent.click(screen.getByText("Queue")); });
  expect(send.mock.calls[0][0]).toMatchObject({ text: "Question 5", artifacts: [{ revisionId: "first", ticket: "7" }] });
});

it("decodes quoted CSV cells, bounds table size and leaves malformed data as text", () => {
  expect(csvRows('name,note\r\na,"one, ""two""\nthree"\r\n')).toEqual([["name", "note"], ["a", 'one, "two"\nthree']]);
  expect(csvRows('"incomplete')).toBeUndefined();
  expect(csvRows(",".repeat(40))).toBeUndefined();
  expect(csvRows("row\n".repeat(101))).toBeUndefined();
});

function preview(displayName: string, type: string, body = "") {
  const fetch = vi.spyOn(globalThis, "fetch").mockResolvedValueOnce(new Response(null, { headers: { "Content-Type": type } }))
    .mockResolvedValueOnce(new Response(body));
  const item = create(MediaSchema, { id: "fixed", ticket: "7", displayName });
  render(<QueryClientProvider client={createCache()}><Preview item={item} /></QueryClientProvider>);
  return fetch;
}

it.each([["image/png", "img"], ["audio/ogg", "audio"], ["video/mp4", "video"]])("streams %s directly via the scoped URL", async (type, tag) => {
  const fetch = preview("test.txt", type);
  const node = tag === "img" ? await screen.findByRole("img") : await screen.findByLabelText("test.txt");
  expect(node.localName).toBe(tag);
  expect(node.getAttribute("src")).toBe("/media/tickets/7/fixed/content");
  expect(fetch).toHaveBeenCalledOnce();
});

it("does not embed active PDFs", async () => {
  const fetch = preview("test.pdf", "application/octet-stream");
  await screen.findByText(/PDF preview requires/);
  expect(fetch).toHaveBeenCalledOnce();
  expect(document.querySelector("iframe,object,embed")).toBeNull();
});

it("renders JSON as inert data with a literal source view", async () => {
  const json = '{"key":"<img src=x>"}';
  preview("test.json", "application/octet-stream", json);
  await screen.findByText(/"key": "<img/);
  expect(document.querySelector("img")).toBeNull();
  fireEvent.click(screen.getByText("Show source"));
  expect(document.querySelector("code")?.textContent).toBe(json);
});
