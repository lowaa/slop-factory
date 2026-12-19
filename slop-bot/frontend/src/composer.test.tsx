import { act, fireEvent, render, screen } from "@testing-library/react";
import { create } from "@bufbuild/protobuf";
import { Code, ConnectError } from "@connectrpc/connect";
import { afterEach, expect, it, vi } from "vitest";
import { PromptAction, SendPromptResponseSchema } from "../../webapi/gen/slopbot/web/v1/chat_pb";
import { chats } from "./chat_api";
import { ChatMemory } from "./chat_draft";
import { Composer } from "./composer";
import { running } from "./test/chat";

afterEach(() => vi.restoreAllMocks());

const accepted = create(SendPromptResponseSchema, { messageId: 94n });
const props = { chat: running, continuation: false, connected: true, queueLimit: 4, refresh: vi.fn() };
const field = () => screen.getByRole<HTMLTextAreaElement>("textbox");
const enter = () => fireEvent.keyDown(field(), { key: "Enter" });

it("leaves composition, Shift+Enter and key repeat alone, then queues against the displayed turn", async () => {
  const send = vi.spyOn(chats, "sendPrompt").mockResolvedValue(accepted);
  const draft = new ChatMemory().forChat(7n);
  draft.edit("入力");
  render(<Composer {...props} draft={draft} />);
  fireEvent.compositionStart(field());
  enter();
  fireEvent.compositionEnd(field());
  fireEvent.keyDown(field(), { key: "Enter", isComposing: true });
  fireEvent.keyDown(field(), { key: "Enter", keyCode: 229 });
  fireEvent.keyDown(field(), { key: "Enter", repeat: true });
  expect(fireEvent.keyDown(field(), { key: "Enter", shiftKey: true })).toBe(true);
  expect(send).not.toHaveBeenCalled();
  await act(async () => { enter(); });
  expect(send).toHaveBeenCalledExactlyOnceWith(expect.objectContaining({
    id: 7n, text: "入力", turnId: 43n, action: PromptAction.QUEUE,
  }), expect.anything());
  expect(field().value).toBe("");
});

it.each([Code.Unavailable, Code.FailedPrecondition])("keeps a pending steer isolated through navigation and retries the exact delivery after error %i", async code => {
  const send = vi.spyOn(chats, "sendPrompt").mockResolvedValue(accepted);
  let reject!: (error: unknown) => void;
  send.mockImplementationOnce(() => new Promise((_, failure) => { reject = failure; }));
  const memory = new ChatMemory();
  const one = memory.forChat(7n);
  one.edit("first");
  const { rerender } = render(<Composer {...props} draft={one} />);
  fireEvent.click(screen.getByText("Steer"));
  expect(field().readOnly).toBe(true);
  const two = memory.forChat(8n);
  rerender(<Composer {...props} key="8" chat={{ ...running, id: 8n }} draft={two} />);
  expect(field().value).toBe("");
  fireEvent.change(field(), { target: { value: "second" } });
  await act(async () => reject(new ConnectError("lost", code)));
  expect(field().value).toBe("second");
  expect(screen.queryByRole("alert")).toBeNull();
  rerender(<Composer {...props} key="7" chat={{ ...running, live: false, canSteer: false, turnId: 0n }} draft={memory.forChat(7n)} />);
  expect(field().value).toBe("first");
  enter();
  expect(send).toHaveBeenCalledTimes(1);
  await act(async () => { fireEvent.click(screen.getByText("Retry")); });
  expect(send.mock.calls[0][0]).toMatchObject({ id: 7n, turnId: 43n, action: PromptAction.STEER, text: "first" });
  expect(send.mock.calls[1][0]).toEqual(send.mock.calls[0][0]);
  expect(two.snapshot().text).toBe("second");
});

it("requires explicit continuation and preserves the draft when a turn is refused", async () => {
  const send = vi.spyOn(chats, "sendPrompt").mockRejectedValue(new ConnectError("expired", Code.FailedPrecondition));
  const draft = new ChatMemory().forChat(7n);
  draft.edit("continue here");
  render(<Composer {...props} draft={draft} chat={{ ...running, live: false }} continuation />);
  enter();
  expect(send).not.toHaveBeenCalled();
  await act(async () => { fireEvent.click(screen.getByText("Continue")); });
  expect(send.mock.calls[0][0]).toMatchObject({ action: PromptAction.CONTINUE, turnId: 0n });
  expect(field().value).toBe("continue here");
  expect(props.refresh).toHaveBeenCalledOnce();
});
