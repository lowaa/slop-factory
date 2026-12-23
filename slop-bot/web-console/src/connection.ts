import { useEffect, useLayoutEffect, useRef, useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { followWork } from "./activity";
import type { Connection } from "./model";
import { capabilities, dashboard } from "./queries";

export function useConnection(): Connection {
  const cache = useQueryClient();
  const health = useQuery({
    ...capabilities,
    refetchInterval: query => query.state.data?.healthy && !query.state.error ? false : 5000,
  });
  const enabled = !!health.data?.healthy;
  const work = useQuery({ ...dashboard, enabled, refetchInterval: query => query.state.error ? 5000 : false });
  const generation = work.data?.retentionGeneration;
  const previous = useRef<string | undefined>(undefined);
  useLayoutEffect(() => {
    if (!generation) return;
    if (previous.current && previous.current !== generation) {
      void cache.resetQueries({ predicate: ({ queryKey: [kind, name] }) =>
        (kind === "work" && name !== "dashboard") ||
        ["media", "media-item", "preview", "chat-home", "chat-history"].includes(String(kind)) });
    }
    previous.current = generation;
  }, [cache, generation]);
  const [live, setLive] = useState<boolean>();
  const ready = enabled && !!work.data;
  useEffect(() => {
    if (!ready) return undefined;
    return followWork(cache, setLive);
  }, [cache, ready]);

  function state() {
    if (health.isPending) return "pending";
    if (health.isError || !enabled || work.isError) return "error";
    if (!ready || live === undefined) return "pending";
    return live ? "connected" : "disconnected";
  }

  return {
    state: state(),
    snapshot: work.data,
    exposed: health.data?.exposed ?? document.documentElement.dataset.exposed === "true",
    retry: () => {
      void health.refetch();
      if (enabled) void work.refetch();
    },
  };
}
