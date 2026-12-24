import { useEffect, useRef } from "react";
import { queryOptions, useMutation, useQueries, useQuery, useQueryClient } from "@tanstack/react-query";
import { Code, ConnectError } from "@connectrpc/connect";
import { JobState, type Job } from "@slop-factory/voice/admin";
import { newRequestId } from "../request_id";
import { away, type VoiceAdmin } from "./admin";
import { callProblem } from "./words";

const root = "voice-service";

// What the page shows is gone as it is left, or locked.
export function parts({ client, pace }: VoiceAdmin) {
  const kept = { gcTime: 0, refetchInterval: pace.rest };
  return {
    health: queryOptions({ ...kept, queryKey: [root, "health"], queryFn: ({ signal }) => client.getHealth({}, { signal }) }),
    configuration: queryOptions({ ...kept, queryKey: [root, "configuration"], queryFn: async ({ signal }) => (await client.getConfiguration({}, { signal })).configuration! }),
    hardware: queryOptions({ ...kept, queryKey: [root, "hardware"], queryFn: async ({ signal }) => (await client.getHardware({}, { signal })).graphicsCards }),
    models: queryOptions({ ...kept, queryKey: [root, "models"], queryFn: ({ signal }) => client.listModels({}, { signal }) }),
    jobs: queryOptions({ ...kept, queryKey: [root, "jobs"], queryFn: async ({ signal }) => (await client.listJobs({}, { signal })).jobs }),
  };
}

const checkKey = ["voice-service-check"];

// The file as it is now, read only when asked: it isn't what the service runs.
export function useCheck({ client }: VoiceAdmin) {
  return useQuery({ queryKey: checkKey, gcTime: 0, enabled: false, queryFn: ({ signal }) => client.checkConfiguration({}, { signal }) });
}
export type Check = ReturnType<typeof useCheck>;

const running = (job: Job) => job.state === JobState.RUNNING;

// useJobs is the service's jobs, the newest first. As one ends, everything
// else is read again.
export function useJobs(admin: VoiceAdmin) {
  const cache = useQueryClient();
  const list = useQuery(parts(admin).jobs);
  const followed = useQueries({
    queries: (list.data ?? []).filter(running).map(({ id }) => ({
      queryKey: [root, "job", id], gcTime: 0, refetchInterval: admin.pace.job,
      queryFn: async ({ signal }: { signal: AbortSignal }) => (await admin.client.getJob({ id }, { signal })).job!,
    })),
  });
  const latest = new Map(followed.flatMap(({ data }) => data ? [[data.id, data]] : []));
  const jobs = list.data?.map(job => latest.get(job.id) ?? job);
  const forgotten = followed.filter(({ error }) => error && ConnectError.from(error).code === Code.NotFound).length;
  const ended = jobs && [...jobs.filter(job => !running(job)).map(({ id }) => id), forgotten].join();
  const before = useRef(ended);
  useEffect(() => {
    const first = before.current === undefined;
    if (before.current === ended) return;
    before.current = ended;
    if (!first) void cache.invalidateQueries({ queryKey: [root] });
  }, [cache, ended]);
  return jobs;
}

export type Work = { kind: "reload" } | { kind: "install" | "verify" | "update" | "remove"; names: string[] };

async function begin({ client }: VoiceAdmin, work: Work, requestId: string) {
  switch (work.kind) {
    case "reload": return (await client.reloadConfiguration({ requestId })).job!;
    case "install": return (await client.installModels({ requestId, names: work.names })).job!;
    case "verify": return (await client.verifyModels({ requestId, names: work.names })).job!;
    case "update": return (await client.updateModels({ requestId, names: work.names })).job!;
    default: return (await client.removeModels({ requestId, names: work.names })).job!;
  }
}

// useWork starts jobs. One whose answer was lost is asked for again under the
// same request ID, so it is never done twice.
export function useWork(admin: VoiceAdmin) {
  const cache = useQueryClient();
  const { queryKey } = parts(admin).jobs;
  const { mutate, variables, data, error, isPending, reset } = useMutation({
    mutationFn: ({ work, requestId }: { work: Work; requestId: string }) => begin(admin, work, requestId),
    networkMode: "always", gcTime: 0,
    retry: (failures, problem) => failures < 2 && away(problem),
    retryDelay: admin.pace.job,
    onSuccess: async (job, { work }) => {
      // It is no longer what a reload would do.
      if (work.kind === "reload") void cache.resetQueries({ queryKey: checkKey });
      // One already under way would bring back a list without this job.
      await cache.cancelQueries({ queryKey });
      cache.setQueryData(queryKey, (jobs: Job[] = []) => [job, ...jobs.filter(({ id }) => id !== job.id)]);
    },
  });
  return {
    start: (work: Work) => mutate({ work, requestId: newRequestId() }),
    starting: isPending,
    // The last one started from here.
    started: data?.id,
    problem: error ? callProblem(error) : undefined,
    again: error && away(error) ? () => mutate(variables) : undefined,
    dismiss: reset,
  };
}
export type Starter = ReturnType<typeof useWork>;
