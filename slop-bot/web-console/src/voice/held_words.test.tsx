import { act, render, screen } from "@testing-library/react";
import { afterEach, beforeEach, expect, it, vi } from "vitest";
import { VoiceBench } from "../test/voice";
import type { HeldWords } from "./held";
import { HeldBack } from "./held_words";

const words = (key: number, text: string): HeldWords => ({ key, text, why: "brief", doubts: [], chat: { id: "7", title: "Review" } });
const button = (name: string) => screen.getByRole("button", { name });

beforeEach(() => { vi.useFakeTimers(); });
afterEach(() => { vi.useRealTimers(); });

it("takes no press meant for the words that were there before", () => {
  const { desk } = new VoiceBench();
  const send = vi.spyOn(desk, "sendHeld");
  const { rerender } = render(<HeldBack desk={desk} held={[words(1, "One.")]} />);
  act(() => { vi.advanceTimersByTime(500); });
  expect(button("Send “One.”").getAttribute("aria-disabled")).toBe("false");

  rerender(<HeldBack desk={desk} held={[words(1, "One."), words(2, "Two.")]} />);
  button("Send “Two.”").click();
  button("Dismiss “Two.”").click();
  expect(send).not.toHaveBeenCalled();
  act(() => { vi.advanceTimersByTime(500); });
  button("Send “Two.”").click();
  expect(send.mock.calls).toEqual([[2]]);
});

it("keeps all where they are while they are shown, and dismisses just those", () => {
  const { desk } = new VoiceBench();
  const show = vi.spyOn(desk, "showHeld");
  const drop = vi.spyOn(desk, "dropHeldWords");
  const { unmount } = render(<HeldBack desk={desk} held={[words(1, "One."), words(2, "Two.")]} />);
  expect(screen.queryByRole("button", { name: "Dismiss all" })).toBeNull();
  act(() => { button("1 more not sent").click(); });
  expect(show).toHaveBeenLastCalledWith(true);
  button("Dismiss all").click();
  expect(drop).not.toHaveBeenCalled();
  act(() => { vi.advanceTimersByTime(500); });
  button("Dismiss all").click();
  expect(drop.mock.calls).toEqual([[2, true]]);
  unmount();
  expect(show).toHaveBeenLastCalledWith(false);
});
