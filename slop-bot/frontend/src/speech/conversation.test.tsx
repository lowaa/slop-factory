import { act, fireEvent, render, screen } from "@testing-library/react";
import { create } from "@bufbuild/protobuf";
import { expect, it, vi } from "vitest";
import { EntrySchema } from "../../../webapi/gen/slopbot/web/v1/web_pb";
import { ConversationSpeech } from "./conversation";
import type { SpeechProvider } from "./provider";

const button = (name: string) => screen.getByRole<HTMLButtonElement>("button", { name });

function setup() {
  const speak = vi.fn<NonNullable<SpeechProvider["playback"]>["speak"]>();
  const listen = vi.fn<NonNullable<SpeechProvider["dictation"]>["listen"]>();
  const provider = {
    playback: { speak, disclosure: "Read online", watchVoices: () => () => {} },
    dictation: { listen, disclosure: "Use microphone" },
  };
  const props = { provider, kind: "message" as const, target: "Queue to chat 7 turn 1", text: "",
    disabled: false, busy: false, confirm: vi.fn(), dictate: vi.fn(), attention: 1 };
  const view = render(<ConversationSpeech {...props} />);
  fireEvent.click(button("Speech"));
  return { ...view, props, speak, listen };
}

it("reads new assistant entries once, filters tools and announces only opted-in increases", () => {
  const { rerender, props, speak } = setup();
  const update = (position: bigint, kind: string, attention: number) => {
    const reply = create(EntrySchema, { position, kind, text: "Ready. Check the build.\nSecret: example" });
    rerender(<ConversationSpeech {...props} reply={reply} attention={attention} />);
  };
  update(1n, "assistant", 2);
  fireEvent.click(screen.getByLabelText(/Read new/));
  update(2n, "tool", 3);
  expect(speak).not.toHaveBeenCalled();
  update(3n, "assistant", 3);
  expect(speak.mock.calls[0][0].text).toBe("Ready.");
  act(() => speak.mock.calls[0][0].ended());
  fireEvent.click(screen.getByLabelText(/Full replies/));
  fireEvent.click(screen.getByLabelText(/Announce/));
  update(3n, "assistant", 2);
  expect(speak).toHaveBeenCalledTimes(1);
  update(4n, "assistant", 3);
  expect(speak.mock.calls[1][0].text).toBe("3 items need attention. Ready. Check the build.");
});

it("invalidates readback even when the draft and chat stay the same across a turn change", () => {
  const { rerender, props, speak } = setup();
  const draft = { ...props, text: "Check progress", dictated: true };
  rerender(<ConversationSpeech {...draft} />);
  fireEvent.click(button("Review message"));
  const first = speak.mock.calls[0][0];
  expect(first.text).toBe("Queue to chat 7 turn 1. Check progress");
  expect(button("Confirm message").disabled).toBe(true);
  rerender(<ConversationSpeech {...draft} target="Queue to chat 7 turn 2" />);
  expect(first.signal.aborted).toBe(true);
  act(() => first.ended());
  expect(screen.queryByText("Confirm message")).toBeNull();
  fireEvent.click(button("Review message"));
  act(() => speak.mock.calls[1][0].ended());
  fireEvent.click(button("Confirm message"));
  expect(props.confirm).toHaveBeenCalledOnce();
});

it("keeps filtered readbacks on screen and waits for an explicit confirmation", () => {
  const { rerender, props, speak } = setup();
  rerender(<ConversationSpeech {...props} text="password: example" dictated />);
  fireEvent.click(button("Review message"));
  expect(speak).not.toHaveBeenCalled();
  expect(screen.getByText("password: example")).toBeDefined();
  fireEvent.click(button("Cancel review"));
  expect(props.confirm).not.toHaveBeenCalled();
});

it("revoking microphone consent during playback permanently cancels the pending restart", () => {
  const { listen, speak } = setup();
  const consent = screen.getByLabelText("Use microphone");
  fireEvent.click(consent);
  fireEvent.click(button("Hands-free"));
  act(() => listen.mock.calls[0][0].final("status"));
  const reply = speak.mock.calls[0][0];
  fireEvent.click(consent);
  fireEvent.click(consent);
  act(() => reply.ended());
  expect(listen).toHaveBeenCalledTimes(1);
});
