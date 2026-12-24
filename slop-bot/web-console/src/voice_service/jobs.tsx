import { useMutation, useQueryClient } from "@tanstack/react-query";
import Button from "@slop-factory/ui/button";
import { timestampDate } from "@bufbuild/protobuf/wkt";
import { JobState, type Job } from "@slop-factory/voice/admin";
import type { VoiceAdmin } from "./admin";
import { Problems, Reloaded } from "./reload_result";
import type { Starter } from "./use_service";
import { callProblem, jobFailure, jobTitle, outcomeWords, providerProblem, profileName, size } from "./words";

function JobResult({ job: { outcomes, reload, failure } }: { job: Job }) {
  return (
    <>
      {outcomes.length > 0 && <ul>{outcomes.map(o => <li key={o.model}><strong>{o.model}:</strong> {outcomeWords(o)}.</li>)}</ul>}
      {reload && <Reloaded result={reload} />}
      {failure && <p>{jobFailure(failure)}</p>}
      {!!failure?.providers.length && <ul>{failure.providers.map(p => <li key={profileName(p.profile!)}><strong>{profileName(p.profile!)}:</strong> {providerProblem(p)}</li>)}</ul>}
      {!!failure?.problems.length && <Problems problems={failure.problems} />}
    </>
  );
}

export function RecentJobs({ jobs }: { jobs?: Job[] }) {
  const ended = jobs?.filter(({ state }) => state !== JobState.RUNNING);
  if (!ended?.length) return null;
  return (
    <section aria-label="Recent jobs">
      <h2>Recent jobs</h2>
      <p>Slop Voice forgets these when it restarts.</p>
      {ended.map(job => (
        <details key={job.id}>
          <summary>{jobTitle(job)}{job.finishedAt && <small> {timestampDate(job.finishedAt).toLocaleString()}</small>}</summary>
          <JobResult job={job} />
        </details>
      ))}
    </section>
  );
}

// JobBar stays in view, as what it tells of may have been started anywhere on
// the page.
export function JobBar({ admin, work, jobs }: { admin: VoiceAdmin; work: Starter; jobs: Job[] }) {
  const running = jobs.filter(({ state }) => state === JobState.RUNNING);
  const last = jobs.find(({ id, state }) => id === work.started && state !== JobState.RUNNING);
  if (!running.length && !last && !work.problem && !work.starting) return null;
  return (
    <section className="service-jobs" aria-label="Jobs">
      {running.map(job => <Running key={job.id} admin={admin} job={job} />)}
      {work.starting && <output>Asking Slop Voice…</output>}
      {last && (
        <div role={last.state === JobState.FAILED ? "alert" : "status"}>
          <strong>{jobTitle(last)}</strong>
          <JobResult job={last} />
        </div>
      )}
      {work.problem && <p role="alert">{work.problem}</p>}
      {(last ?? work.problem) && (
        <div className="buttons">
          {work.again && <Button onClick={work.again}>Try again</Button>}
          <Button onClick={work.dismiss}>Dismiss</Button>
        </div>
      )}
    </section>
  );
}

function Running({ admin, job }: { admin: VoiceAdmin; job: Job }) {
  const cache = useQueryClient();
  const { download } = job;
  const cancel = useMutation({
    mutationFn: () => admin.client.cancelJob({ id: job.id }), networkMode: "always",
    onSettled: () => cache.invalidateQueries({ queryKey: ["voice-service"] }),
  });
  return (
    <div className="service-running">
      <output>{jobTitle(job)}</output>
      <Button disabled={cancel.isPending || cancel.isSuccess} onClick={() => cancel.mutate()}>{cancel.isSuccess ? "Cancelling…" : "Cancel"}</Button>
      {download && (
        <label>{download.model}: {size(download.receivedBytes)} of {size(download.totalBytes)}
          <progress max={Number(download.totalBytes)} value={Number(download.receivedBytes)} /></label>
      )}
      {cancel.error && <p role="alert">{callProblem(cancel.error)}</p>}
    </div>
  );
}
