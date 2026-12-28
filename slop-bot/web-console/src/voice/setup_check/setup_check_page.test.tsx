import { act, fireEvent, render, screen } from "@testing-library/react";
import { afterEach, beforeEach, expect, it, vi } from "vitest";
import { VoiceBench } from "../../test/voice";
import { SetupCheckPage } from "./setup_check_page";

// It is a link, which needs the router that there is none of here.
vi.mock("../back_to_talking", () => ({ BackToTalking: () => null }));

let b: VoiceBench;

const tap = (name: string) => { fireEvent.click(screen.getByRole("button", { name })); };
const talks = (text: string, levelDb: number) => act(() => b.utters(text, [], levelDb));

beforeEach(async () => {
  vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout", "setInterval", "clearInterval", "performance"] });
  b = new VoiceBench();
  b.renewAfterMs = 1_000_000;
  render(<SetupCheckPage parts={b.parts} chat="7" />);
  await act(async () => { await b.settle(); await b.connect(); });
  while (!screen.queryByRole("heading", { name: "Other people talking" })) tap("Skip this step");
  tap("Start the microphone");
  await act(() => b.connect());
  act(() => { for (let i = 0; i < 6; i++) b.hear(); });
  tap("Begin");
});
afterEach(() => { vi.useRealTimers(); });

const isOver = () => act(async () => { await vi.advanceTimersByTimeAsync(15_000); await b.settle(); });

it("says that some of the list was taken for the user, if some of it was kept back", async () => {
  await talks("And now the weather for the weekend.", -20);
  await talks("Then the football results.", -45);
  await isOver();
  expect(screen.getByText("Some of this was taken for you:")).toBeTruthy();
  expect(screen.getByText(/“Then the football results.”/).textContent).toContain("Kept back, not sent:");
});

it("says that all of it was, if none was kept back", async () => {
  await talks("And now the weather for the weekend.", -20);
  await isOver();
  expect(screen.getByText("This was taken for you:")).toBeTruthy();
});
