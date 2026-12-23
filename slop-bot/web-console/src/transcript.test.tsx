import { act, fireEvent, render, screen } from "@testing-library/react";
import { Code, ConnectError } from "@connectrpc/connect";
import { afterEach, beforeEach, expect, it, vi } from "vitest";
import { Transcript } from "./transcript";
import { TranscriptReader, type Reading, type TranscriptSource } from "./transcript_reader";
import { batch, cursor } from "./test/transcript";

beforeEach(() => { vi.useFakeTimers(); });
afterEach(() => { vi.useRealTimers(); vi.restoreAllMocks(); vi.unstubAllGlobals(); });

async function frame() {
  await act(async () => { await vi.advanceTimersByTimeAsync(17); });
}

it("resumes after transport loss from the last applied bigint cursor, drops replay and stops on end", async () => {
  const n = 9007199254740999n;
  const calls: bigint[] = [];
  const source: TranscriptSource = {
    async page() { return batch(n, ["One"]); },
    async *follow(_, after) {
      calls.push(after.position);
      if (after.position === n) {
        yield batch(n + 1n, ["Two"]);
        throw new ConnectError("lost", Code.Unavailable);
      }
      yield batch(n + 1n, []);
      yield batch(n + 2n, ["Two", "Three"], true);
    },
  };
  render(<Transcript id="worker" source={source} />);
  await frame();
  screen.getByText("Reconnecting");
  fireEvent.click(screen.getByText("Pause"));
  await act(async () => { await vi.advanceTimersByTimeAsync(600); });
  screen.getByText("Ended · Paused");
  expect(screen.queryByText("Three")).toBeNull();
  fireEvent.click(screen.getByText("Jump to latest (1 new)"));
  await frame();
  screen.getByText("Three");
  expect(screen.getAllByRole("article")).toHaveLength(3);
  window.dispatchEvent(new Event("online"));
  expect(calls).toEqual([n, n + 1n]);
});

it("drops stale paused pages on an expired history cursor and clears expanded output", async () => {
  let pages = 0;
  const source: TranscriptSource = {
    async page(_, before) {
      if (before) throw new ConnectError("expired", Code.OutOfRange);
      if (pages++) return batch(3n, ["Replacement"], true);
      const initial = batch(3n, ["Private output"], true);
      initial.entries[0].kind = "tool_result";
      return { ...initial, older: cursor(3n) };
    },
    follow() { throw new Error("Ended"); },
  };
  render(<Transcript id="worker" source={source} />);
  await frame();
  fireEvent.click(screen.getByText("Output"));
  fireEvent.click(screen.getByText("Load older"));
  await frame();
  screen.getByText("Replacement");
  expect(screen.queryByText("Private output")).toBeNull();
  expect(screen.queryByText(/Jump to latest/)).toBeNull();
});

it("re-snapshots on stream expiry and ignores a late snapshot after switching twice", async () => {
  let finish!: (value: ReturnType<typeof batch>) => void;
  let first!: AbortSignal;
  const slow: TranscriptSource = {
    page(signal) {
      first = signal;
      return new Promise(resolve => { finish = resolve; });
    },
    follow() { throw new Error("Cancelled"); },
  };
  let attempts = 0;
  const source: TranscriptSource = {
    async page() { return attempts++ ? batch(1n, ["Fresh"], true) : batch(1n, ["Stale"]); },
    follow() { throw new ConnectError("expired", Code.OutOfRange); },
  };
  const { rerender } = render(<Transcript id="a" source={slow} />);
  rerender(<Transcript id="b" source={{ ...slow, page: () => new Promise(() => {}) }} />);
  rerender(<Transcript id="c" source={source} />);
  expect(first.aborted).toBe(true);
  finish(batch(1n, ["Wrong"], true));
  await frame();
  screen.getByText("Fresh");
  expect(attempts).toBe(2);
  expect(screen.queryByText("Wrong")).toBeNull();
  expect(screen.queryByText("Stale")).toBeNull();
});

it("cancels a hidden stream, then resumes without admitting its late batch", async () => {
  const hidden = vi.spyOn(document, "hidden", "get").mockReturnValue(false);
  let active!: AbortSignal;
  const source: TranscriptSource = {
    async page() { return batch(0n, []); },
    async *follow(signal, after) {
      if (after.position === 0n) {
        active = signal;
        yield batch(1n, ["First"]);
        await new Promise(resolve => signal.addEventListener("abort", resolve));
        yield batch(2n, ["Late"]);
      } else yield batch(2n, ["Second"], true);
    },
  };
  render(<Transcript id="worker" source={source} />);
  await frame();
  hidden.mockReturnValue(true);
  document.dispatchEvent(new Event("visibilitychange"));
  expect(active.aborted).toBe(true);
  hidden.mockReturnValue(false);
  document.dispatchEvent(new Event("visibilitychange"));
  await frame();
  expect(screen.queryByText("Late")).toBeNull();
  screen.getByText("First");
  screen.getByText("Second");
});

it("bounds 100,000 streamed events even when animation frames are throttled", async () => {
  const reader = new TranscriptReader({
    async page() { return batch(0n, []); },
    async *follow() {
      for (let i = 32n; i <= 100000n; i += 32n) {
        yield batch(i, Array.from({ length: 32 }, (_, j) => String(i - 31n + BigInt(j))), i === 100000n);
      }
    },
  });
  const renderFrame = vi.fn<(reading: Reading) => void>();
  const stop = reader.watch(renderFrame);
  await frame();
  stop();
  expect(renderFrame).toHaveBeenCalledTimes(1);
  const [{ tail, status }] = renderFrame.mock.calls[0];
  expect(status).toBe("Ended");
  expect(tail?.entries.length).toBeLessThanOrEqual(96);
  expect(tail?.entries.at(-1)?.text).toBe("100000");
  expect(tail?.older).toEqual(cursor(tail!.entries[0].position));
});

it("copies Markdown source and renders untrusted content without embedding active HTML", async () => {
  const writeText = vi.fn();
  vi.stubGlobal("navigator", { onLine: true, clipboard: { writeText } });
  const text = "**Hello** ![test](https://image.invalid) <script>unsafe()</script>";
  const { container } = render(<Transcript id="worker" source={{
    async page() { return batch(1n, [text], true); },
    follow() { throw new Error("Ended"); },
  }} />);
  await frame();
  expect(screen.getByText("Hello").tagName).toBe("STRONG");
  expect(container.querySelector("script, img")).toBeNull();
  await act(async () => { fireEvent.click(screen.getByText("Copy")); });
  expect(writeText).toHaveBeenCalledWith(text);
  screen.getByText("Copied");
});

it("resubscribes from the applied cursor if checkpoints silently stop", async () => {
  let first!: AbortSignal;
  const source: TranscriptSource = {
    async page() { return batch(0n, []); },
    async *follow(signal, after) {
      if (after.position === 0n) {
        first = signal;
        yield batch(1n, ["One"]);
        await new Promise(resolve => signal.addEventListener("abort", resolve));
      } else yield batch(2n, ["Two"], true);
    },
  };
  render(<Transcript id="worker" source={source} />);
  await frame();
  await act(async () => { await vi.advanceTimersByTimeAsync(15000); });
  expect(first.aborted).toBe(true);
  screen.getByText("Two");
  screen.getByText("Ended");
});
