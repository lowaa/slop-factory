import { useEffect, useRef, useState } from "react";
import { useQuery } from "@tanstack/react-query";
import { Code, ConnectError } from "@connectrpc/connect";
import Button from "@slop-factory/ui/button";
import { JobKind, JobState, ModelState, type Job, type ListModelsResponse, type Model, type Preset } from "@slop-factory/voice/admin";
import type { VoiceAdmin } from "./admin";
import { Part } from "./part";
import { parts, type Check, type Starter, type Work } from "./use_service";
import { kindName, profileName, size } from "./words";

export function Models({ admin, work, check, jobs }: { admin: VoiceAdmin; work: Starter; check: Check; jobs: Job[] }) {
  const query = useQuery(parts(admin).models);
  const untold = !!query.error && ConnectError.from(query.error).code === Code.FailedPrecondition;
  const { refetch } = check;
  const { refetch: list } = query;
  const wrong = !!check.data?.problems.length;
  const latest = useRef({ untold: false, wrong });
  // The models depend on the file, so what is wrong with it is what to show,
  // for as long as it is.
  useEffect(() => {
    const before = latest.current;
    latest.current = { untold, wrong };
    if (untold !== before.untold && (untold || wrong)) void refetch();
    else if (wrong !== before.wrong && wrong !== untold) void list();
  }, [untold, wrong, refetch, list]);
  return (
    <Part title="Models" query={query} explained={untold ? <p role="alert">The configuration file is invalid, so the models can’t be told. What is wrong is under Configuration.</p> : undefined}>
      {listing => <Listing listing={listing} work={work} jobs={jobs} />}
    </Part>
  );
}

// Nothing is offered for a state that this page is too old to know.
const installed = ({ state }: Model) => [ModelState.INSTALLED, ModelState.OUTDATED, ModelState.UNCATALOGUED].some(known => known === state);

function Listing({ listing: { models, presets }, work, jobs }: { listing: ListModelsResponse; work: Starter; jobs: Job[] }) {
  const running = jobs.filter(({ kind, state }) => state === JobState.RUNNING && kind !== JobKind.RELOAD);
  const bulk = work.starting || running.length > 0;
  // A job without names is about every installed model.
  const busy = (names: string[]) => work.starting || running.some(job => !job.names.length || job.names.some(name => names.includes(name)));
  const members = (name: string) => presets.filter(preset => preset.models.includes(name)).map(preset => preset.name);
  const any = models.some(installed);
  return (
    <>
      <p>Installing a model doesn’t use it: a profile in the configuration does, after a reload.</p>
      {any && (
        <div className="buttons">
          <Button disabled={bulk} onClick={() => work.start({ kind: "verify", names: [] })}>Verify all installed</Button>
          <Button disabled={bulk} onClick={() => work.start({ kind: "update", names: [] })}>Update all installed</Button>
        </div>
      )}
      {presets.length > 0 && (
        <>
          <h3>Sets</h3>
          <ul className="service-list">{presets.map(p => <SetOf key={p.name} preset={p} models={models} busy={busy([p.name, ...p.models])} start={work.start} />)}</ul>
        </>
      )}
      <h3>Each model</h3>
      <ul className="service-list">{models.map(m => <Row key={m.name} model={m} damaged={damaged(m.name, jobs)} busy={busy([m.name, ...members(m.name)])} start={work.start} />)}</ul>
    </>
  );
}

// Only verifying tells, so what the latest job made of the model counts.
function damaged(name: string, jobs: Job[]) {
  return jobs.flatMap(({ outcomes }) => outcomes).find(({ model }) => model === name)?.failure === "damaged";
}

interface Actions {
  busy: boolean;
  start: (work: Work) => void;
}

function SetOf({ preset: { name, description, models: names }, models, busy, start }: { preset: Preset; models: Model[] } & Actions) {
  const missing = models.filter(m => names.includes(m.name) && !installed(m));
  return (
    <li>
      <h4>{name}</h4>
      <p>{description}</p>
      <small>{names.join(", ")}</small>
      {missing.length ? <Button disabled={busy} aria-label={`Install ${name}`} onClick={() => start({ kind: "install", names: [name] })}>Install, {size(missing.reduce((sum, m) => sum + m.sizeBytes, 0n))}</Button>
        : <p>All installed</p>}
    </li>
  );
}

const states: Partial<Record<ModelState, string>> = {
  [ModelState.NOT_INSTALLED]: "Not installed", [ModelState.INSTALLED]: "Installed", [ModelState.OUTDATED]: "Update available",
  [ModelState.UNCATALOGUED]: "Installed, but no longer in the catalogue",
};

function Row({ model, damaged: broken, busy, start }: { model: Model; damaged: boolean } & Actions) {
  const { name, kind, state, sizeBytes, licence, description, devices, selectedBy } = model;
  const about = [kind && kindName(kind), sizeBytes && size(sizeBytes), devices.join(" or "), licence].filter(Boolean);
  const act = (verb: string, work: Work["kind"] & ("install" | "verify" | "update")) => (
    <Button disabled={busy} aria-label={`${verb} ${name}`} onClick={() => start({ kind: work, names: [name] })}>{verb}</Button>
  );
  return (
    <li>
      <h4>{name} <small>{broken ? "Damaged" : states[state] ?? "State unknown"}</small></h4>
      {description && <p>{description}</p>}
      <small>{about.join(" · ")}</small>
      {selectedBy.length > 0 && <p>Used by {selectedBy.map(profileName).join(", ")}</p>}
      <div className="buttons">
        {state === ModelState.NOT_INSTALLED && act("Install", "install")}
        {broken && act("Install again", "install")}
        {state === ModelState.OUTDATED && act("Update", "update")}
        {installed(model) && act("Verify", "verify")}
        {installed(model) && !selectedBy.length && <Remove name={name} busy={busy} start={start} />}
      </div>
      {installed(model) && !selectedBy.length && <HowToUse model={model} />}
    </li>
  );
}

function Remove({ name, busy, start }: { name: string } & Actions) {
  const [asking, setAsking] = useState(false);
  if (!asking) return <Button variant="danger" disabled={busy} aria-label={`Remove ${name}`} onClick={() => setAsking(true)}>Remove</Button>;
  return (
    <fieldset className="service-remove">
      <p>Delete {name} from Slop Voice’s machine?</p>
      <Button onClick={() => setAsking(false)}>Keep it</Button>
      <Button variant="danger" disabled={busy} onClick={() => { setAsking(false); start({ kind: "remove", names: [name] }); }}>Delete</Button>
    </fieldset>
  );
}

// As `slop-voice model install` prints it.
function HowToUse({ model: { name, kind, adapter, devices, voices } }: { model: Model }) {
  if (!adapter || !devices.length) return null;
  const profile = [`selected:`, `  ${kind}: ${name}`, `${kind}:`, `  ${name}:`, `    adapter: ${adapter}`, `    model: ${name}`, `    device: ${devices[0]}`];
  if (voices.length) profile.push(`    voices: [${voices.join(", ")}]`);
  return (
    <details>
      <summary>How to use {name}</summary>
      <p>Put this in the configuration on Slop Voice’s machine, unless a profile there has it already. Then check and reload.</p>
      <pre><code>{profile.join("\n")}</code></pre>
    </details>
  );
}
