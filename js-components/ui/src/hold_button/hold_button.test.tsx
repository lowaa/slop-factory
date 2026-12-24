import { beforeEach, describe, expect, it, vi } from "vitest";
import { act, createEvent, fireEvent, render, screen } from "@testing-library/react";
import HoldButton from "./hold_button";

const log: string[] = [];
const handlers = { onPress: () => log.push("press"), onRelease: () => log.push("release"), onCancel: () => log.push("cancel") };
const pointer = { pointerId: 5, button: 0, isPrimary: true, clientX: 50, clientY: 30 };

function show(props = {}) {
  const view = render(<HoldButton {...handlers} {...props}>Hold to talk</HoldButton>);
  const button = screen.getByRole("button");
  // jsdom has neither.
  button.setPointerCapture = vi.fn();
  button.getBoundingClientRect = () => new DOMRect(0, 0, 100, 60);
  return { ...view, button };
}

beforeEach(() => { log.length = 0; });

describe("a pointer", () => {
  it("holds until it is let go on the button", () => {
    const { button } = show();
    fireEvent.pointerDown(button, pointer);
    expect(button.setPointerCapture).toHaveBeenCalledWith(5);
    expect(button).toHaveAttribute("data-held", "true");
    fireEvent.pointerMove(button, { ...pointer, clientX: 115 });
    expect(log).toEqual(["press"]);
    fireEvent.pointerUp(button, pointer);
    fireEvent.lostPointerCapture(button, pointer);
    expect(log).toEqual(["press", "release"]);
    expect(button).toHaveAttribute("data-held", "false");
  });

  it("cancels once by sliding off, and coming back changes nothing", () => {
    const { button } = show();
    fireEvent.pointerDown(button, pointer);
    fireEvent.pointerMove(button, { ...pointer, clientY: 200 });
    fireEvent.pointerMove(button, pointer);
    fireEvent.pointerUp(button, pointer);
    expect(log).toEqual(["press", "cancel"]);
  });

  it.each([
    ["the system", (b: HTMLElement) => fireEvent.pointerCancel(b, pointer)],
    ["losing the pointer", (b: HTMLElement) => fireEvent.lostPointerCapture(b, pointer)],
    ["letting go elsewhere", (b: HTMLElement) => fireEvent.pointerUp(b, { ...pointer, clientX: 900 })],
    ["Escape", (b: HTMLElement) => fireEvent.keyDown(b, { key: "Escape" })],
    ["losing the focus", (b: HTMLElement) => fireEvent.blur(b)],
    ["another window", () => fireEvent.blur(window)],
    ["leaving the page", () => fireEvent(window, new Event("pagehide"))],
    ["a hidden page", () => {
      const state = vi.spyOn(document, "visibilityState", "get").mockReturnValue("hidden");
      fireEvent(document, new Event("visibilitychange"));
      state.mockRestore();
    }],
  ])("is cancelled by %s", (_, how) => {
    const { button } = show();
    fireEvent.pointerDown(button, pointer);
    how(button);
    fireEvent.pointerUp(button, pointer);
    expect(log).toEqual(["press", "cancel"]);
  });

  it("is cancelled when the button is disabled or goes away", () => {
    const { button, rerender, unmount } = show();
    fireEvent.pointerDown(button, pointer);
    rerender(<HoldButton {...handlers} disabled>Hold to talk</HoldButton>);
    expect(log).toEqual(["press", "cancel"]);
    rerender(<HoldButton {...handlers}>Hold to talk</HoldButton>);
    fireEvent.pointerDown(button, pointer);
    act(() => unmount());
    expect(log).toEqual(["press", "cancel", "press", "cancel"]);
  });

  it("ignores a second finger and other buttons", () => {
    const { button } = show();
    fireEvent.pointerDown(button, { ...pointer, button: 2 });
    fireEvent.pointerDown(button, { ...pointer, isPrimary: false });
    expect(log).toEqual([]);
    fireEvent.pointerDown(button, pointer);
    fireEvent.pointerUp(button, { ...pointer, pointerId: 6 });
    expect(log).toEqual(["press"]);
  });

  it("opens no menu", () => {
    const { button } = show();
    const menu = createEvent.contextMenu(button);
    fireEvent(button, menu);
    expect(menu.defaultPrevented).toBe(true);
  });
});

describe("a key", () => {
  it.each([" ", "Enter"])("holds until it is let go: %j", key => {
    const { button } = show();
    fireEvent.keyDown(button, { key });
    fireEvent.keyDown(button, { key, repeat: true });
    fireEvent.keyUp(button, { key: "a" });
    expect(log).toEqual(["press"]);
    fireEvent.keyUp(button, { key });
    expect(log).toEqual(["press", "release"]);
  });

  it("leaves other keys alone", () => {
    const { button } = show();
    expect(fireEvent.keyDown(button, { key: "Tab" })).toBe(true);
    expect(fireEvent.keyDown(button, { key: "Escape" })).toBe(true);
    expect(log).toEqual([]);
  });
});
