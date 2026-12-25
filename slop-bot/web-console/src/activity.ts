import { Code, ConnectError } from "@connectrpc/connect";
import type { QueryClient } from "@tanstack/react-query";
import { capabilities, client, dashboard, workKey } from "./queries";
import { Reconnector, type Heard } from "./reconnector";

async function refreshWorkspace(cache: QueryClient) {
  await Promise.all([
    cache.invalidateQueries({ queryKey: capabilities.queryKey }),
    cache.invalidateQueries({ queryKey: workKey }),
  ]);
}

// Only the stream owns the resume position. A later snapshot can already
// include events the follower hasn't delivered yet.
export function followWork(cache: QueryClient, live: (connected: boolean) => void) {
  let after = cache.getQueryData(dashboard.queryKey)?.cursor;
  let refresh: ReturnType<typeof setTimeout> | undefined;
  let liveState: boolean | undefined;
  let started = false;
  let stopped = false;

  function report(connected: boolean) {
    if (liveState === connected) return;
    liveState = connected;
    live(connected);
  }

  function invalidate() {
    if (refresh !== undefined || stopped) return;
    // Coalesce bursts from a busy stream to one refresh at a time.
    refresh = setTimeout(() => {
      refresh = undefined;
      void cache.invalidateQueries({ queryKey: workKey }, { cancelRefetch: false });
    }, 250);
  }

  async function read(signal: AbortSignal, heard: Heard) {
    const reconnect = started;
    started = true;
    if (after === undefined) {
      const snapshot = await cache.fetchQuery(dashboard);
      if (signal.aborted) return false;
      after = snapshot.cursor;
    }
    heard.expect();
    let first = true;
    for await (const batch of client.followActivity({ after }, { signal })) {
      if (signal.aborted) return false;
      heard.batch();
      if (first) {
        first = false;
        if (reconnect) await refreshWorkspace(cache);
        else invalidate();
        if (signal.aborted) return false;
        report(true);
      } else invalidate();
      after = batch.cursor;
    }
    return false;
  }

  const link = new Reconnector({
    read,
    status(status) {
      if (status === "connecting" && !liveState) return;
      report(false);
    },
    failed(error) {
      if (ConnectError.from(error).code === Code.OutOfRange) {
        after = undefined;
        return "restart";
      }
      return "retry";
    },
  });
  const stop = link.watch();
  return () => {
    stopped = true;
    stop();
    clearTimeout(refresh);
    refresh = undefined;
  };
}
