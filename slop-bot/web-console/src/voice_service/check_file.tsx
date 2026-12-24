import { JobKind, JobState, type CheckConfigurationResponse, type Configuration, type Job } from "@slop-factory/voice/admin";
import Button from "@slop-factory/ui/button";
import { away } from "./admin";
import { changesOf, leaving } from "./changes";
import { NeedsRestart, Problems } from "./reload_result";
import type { Check, Starter } from "./use_service";
import { callProblem, destinationWords, kindName } from "./words";

export function CheckFile({ running, work, check, jobs }: { running: Configuration; work: Starter; check: Check; jobs: Job[] }) {
  const reloading = jobs.some(({ kind, state }) => kind === JobKind.RELOAD && state === JobState.RUNNING);
  const { data, error, isFetching, refetch } = check;
  return (
    <div className="service-check">
      <Button disabled={isFetching} onClick={() => void refetch()}>{isFetching ? "Checking…" : data ? "Check the file again" : "Check the file"}</Button>
      {error ? <p role="alert">{away(error) ? "Can’t reach Slop Voice. Try again." : callProblem(error)}</p>
        : data && <Checked running={running} answer={data} busy={reloading || work.starting || isFetching} reload={() => work.start({ kind: "reload" })} />}
    </div>
  );
}

function Checked({ running, answer: { problems, configuration, needsRestart }, busy, reload }: {
  running: Configuration; answer: CheckConfigurationResponse; busy: boolean; reload: () => void;
}) {
  if (!configuration) return <div role="alert"><strong>The file is invalid</strong><Problems problems={problems} /></div>;
  const changes = changesOf(running, configuration);
  const off = leaving(configuration);
  return (
    <div>
      <output><strong>The file is valid</strong></output>
      {changes.length ? <ul>{changes.map(change => <li key={change}>{change}</li>)}</ul>
        : <p>Nothing that can be shown here differs from what runs. Changes to keys, names or pronunciations may not show.</p>}
      <NeedsRestart settings={needsRestart} />
      {off.length > 0 && (
        <div className="service-leaving">
          <strong>Data will leave Slop Voice’s machine</strong>
          <ul>{off.map(({ kind, profile: { name, destination } }) => <li key={`${kind} ${name}`}>{kindName(kind)}, {name}: {destinationWords(kind, destination!)}.</li>)}</ul>
          <p>Each conversation is still asked before it sends anything.</p>
        </div>
      )}
      <p>What is being said finishes as it began. If anything fails to load, the service goes on as it is.</p>
      <Button variant="primary" disabled={busy} onClick={reload}>Reload</Button>
    </div>
  );
}
