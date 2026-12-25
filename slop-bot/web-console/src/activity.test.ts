import { create } from "@bufbuild/protobuf";
import { Code, ConnectError } from "@connectrpc/connect";
import { afterEach, expect, it, vi } from "vitest";
import { FollowActivityResponseSchema, GetDashboardResponseSchema } from "../../webapi/gen/slopbot/web/v1/web_pb";
import { followWork } from "./activity";
import { client, createCache, dashboard, workKey } from "./queries";

afterEach(() => {
  vi.useRealTimers();
  vi.restoreAllMocks();
});

const checkpoint = (cursor: bigint) => create(FollowActivityResponseSchema, { cursor });
const snapshot = (cursor: bigint) => create(GetDashboardResponseSchema, { cursor });

it("coalesces busy batches, resumes the stream independently and replaces an expired cursor", async () => {
  vi.useFakeTimers();
  const cache = createCache();
  const invalidate = vi.spyOn(cache, "invalidateQueries");
  cache.setQueryData(dashboard.queryKey, snapshot(3n));
  const read = vi.spyOn(client, "getDashboard").mockResolvedValue(snapshot(2n));
  const follow = vi.spyOn(client, "followActivity")
    .mockImplementationOnce(async function* () {
      yield checkpoint(3n);
      yield checkpoint(5n);
      yield checkpoint(9n);
      throw new ConnectError("lost", Code.Unavailable);
    })
    .mockImplementationOnce(async function* () {
      yield checkpoint(9n);
      throw new ConnectError("expired", Code.OutOfRange);
    })
    .mockImplementation(async function* (_, options) {
      yield checkpoint(2n);
      await new Promise(resolve => options?.signal?.addEventListener("abort", resolve, { once: true }));
    });
  const live = vi.fn();
  const stop = followWork(cache, live);
  try {
    await vi.advanceTimersByTimeAsync(300);
    expect(live.mock.calls).toEqual([[true], [false]]);
    expect(invalidate).toHaveBeenCalledExactlyOnceWith({ queryKey: workKey }, { cancelRefetch: false });
    cache.setQueryData(dashboard.queryKey, snapshot(42n));
    await vi.advanceTimersByTimeAsync(4000);
    expect(follow.mock.calls.map(([input]) => input.after)).toEqual([3n, 9n, 2n]);
    expect(read).toHaveBeenCalledTimes(1);
  } finally {
    stop();
  }
  await vi.advanceTimersByTimeAsync(30000);
  expect(follow).toHaveBeenCalledTimes(3);
});

it("coalesces batches spread across the refresh window into one refresh", async () => {
  vi.useFakeTimers();
  const cache = createCache();
  cache.setQueryData(dashboard.queryKey, snapshot(1n));
  const invalidate = vi.spyOn(cache, "invalidateQueries");
  vi.spyOn(client, "followActivity").mockImplementation(async function* (_, options) {
    yield checkpoint(1n);
    await new Promise<void>(resolve => { setTimeout(resolve, 100); });
    yield checkpoint(2n);
    await new Promise<void>(resolve => { setTimeout(resolve, 100); });
    yield checkpoint(3n);
    await new Promise(resolve => options?.signal?.addEventListener("abort", resolve, { once: true }));
  });
  const stop = followWork(cache, () => {});
  try {
    await vi.advanceTimersByTimeAsync(300);
    expect(invalidate).toHaveBeenCalledExactlyOnceWith({ queryKey: workKey }, { cancelRefetch: false });
  } finally {
    stop();
  }
});

it("refreshes on idle checkpoints, watchdog expiry and foreground return, and cancels on unmount", async () => {
  vi.useFakeTimers();
  const cache = createCache();
  cache.setQueryData(dashboard.queryKey, snapshot(4n));
  const invalidate = vi.spyOn(cache, "invalidateQueries");
  const follow = vi.spyOn(client, "followActivity").mockImplementation(async function* (_, options) {
    yield checkpoint(4n);
    yield checkpoint(4n);
    await new Promise(resolve => options?.signal?.addEventListener("abort", resolve, { once: true }));
  });
  const live = vi.fn();
  const stop = followWork(cache, live);
  try {
    await vi.advanceTimersByTimeAsync(300);
    expect(invalidate).toHaveBeenCalledTimes(1);
    await vi.advanceTimersByTimeAsync(14800);
    expect(invalidate).toHaveBeenCalledWith({ queryKey: workKey });
    expect(follow.mock.calls[0][1]?.signal?.aborted).toBe(true);
    expect(live.mock.calls).toEqual([[true], [false], [true]]);
    document.dispatchEvent(new Event("visibilitychange"));
    expect(follow.mock.calls[1][1]?.signal?.aborted).toBe(true);
  } finally {
    stop();
  }
  document.dispatchEvent(new Event("visibilitychange"));
  expect(follow).toHaveBeenCalledTimes(3);
  expect(follow.mock.calls[2][1]?.signal?.aborted).toBe(true);
});

it("keeps stale data marked until foreground reads finish", async () => {
  vi.useFakeTimers();
  const cache = createCache();
  cache.setQueryData(dashboard.queryKey, snapshot(4n));
  vi.spyOn(client, "followActivity").mockImplementation(async function* (_, options) {
    yield checkpoint(4n);
    await new Promise(resolve => options?.signal?.addEventListener("abort", resolve, { once: true }));
  });
  const live = vi.fn();
  const stop = followWork(cache, live);
  try {
    await vi.advanceTimersByTimeAsync(300);
    let complete!: () => void;
    const pending = new Promise<void>(resolve => { complete = resolve; });
    vi.spyOn(cache, "invalidateQueries").mockReturnValue(pending);
    document.dispatchEvent(new Event("visibilitychange"));
    await vi.advanceTimersByTimeAsync(300);
    expect(live).toHaveBeenLastCalledWith(false);
    complete();
    await vi.advanceTimersByTimeAsync(0);
    expect(live).toHaveBeenLastCalledWith(true);
  } finally {
    stop();
  }
});
