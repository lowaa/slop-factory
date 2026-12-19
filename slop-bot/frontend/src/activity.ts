import { Code, ConnectError } from "@connectrpc/connect";
import type { QueryClient } from "@tanstack/react-query";
import { capabilities, client, dashboard, workKey } from "./queries";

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
  let stream: AbortController | undefined;
  let retry: ReturnType<typeof setTimeout>;
  let deadline: ReturnType<typeof setTimeout>;
  let refresh: ReturnType<typeof setTimeout> | undefined;
  let stopped = false;

  function invalidate() {
    if (refresh || stopped) return;
    refresh = setTimeout(() => {
      refresh = undefined;
      void cache.invalidateQueries({ queryKey: workKey }, { cancelRefetch: false });
    }, 250);
  }

  async function connect() {
    clearTimeout(retry);
    clearTimeout(deadline);
    const reconnect = !!stream;
    stream?.abort();
    const controller = new AbortController();
    stream = controller;
    const { signal } = controller;
    const arm = () => {
      clearTimeout(deadline);
      // The daemon sends a checkpoint every five seconds, even when idle.
      deadline = setTimeout(() => {
        live(false);
        void connect();
      }, 15000);
    };
    try {
      if (after === undefined) {
        const snapshot = await cache.fetchQuery(dashboard);
        if (signal.aborted) return;
        after = snapshot.cursor;
      }
      arm();
      let first = true;
      for await (const batch of client.followActivity({ after }, { signal })) {
        if (signal.aborted) return;
        arm();
        if (first) {
          first = false;
          if (reconnect) await refreshWorkspace(cache);
          else invalidate();
          if (signal.aborted) return;
          live(true);
        } else invalidate();
        after = batch.cursor;
      }
    } catch (error) {
      if (signal.aborted) return;
      if (ConnectError.from(error).code === Code.OutOfRange) after = undefined;
    }
    if (signal.aborted) return;
    clearTimeout(deadline);
    live(false);
    retry = setTimeout(() => { void connect(); }, 2000);
  }

  function resume() {
    if (document.hidden) return;
    live(false);
    void connect();
  }

  void connect();
  document.addEventListener("visibilitychange", resume);
  window.addEventListener("online", resume);
  window.addEventListener("pageshow", resume);
  return () => {
    stopped = true;
    stream?.abort();
    clearTimeout(retry);
    clearTimeout(deadline);
    clearTimeout(refresh);
    document.removeEventListener("visibilitychange", resume);
    window.removeEventListener("online", resume);
    window.removeEventListener("pageshow", resume);
  };
}
