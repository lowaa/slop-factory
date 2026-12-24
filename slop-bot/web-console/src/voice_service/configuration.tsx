import { useQuery } from "@tanstack/react-query";
import { defaultsFromWire } from "@slop-factory/voice";
import type { Configuration as Settings, Job, KindSettings, Profile } from "@slop-factory/voice/admin";
import { Cloud } from "lucide-react";
import { codeNames, frequencyNames, presetNames, sensitivityNames, toneNames, verbosityNames } from "../voice/setting_names";
import type { VoiceAdmin } from "./admin";
import { CheckFile } from "./check_file";
import { Part } from "./part";
import { parts, type Check, type Starter } from "./use_service";
import { destinationWords, kindName } from "./words";

export function Configuration({ admin, work, check, jobs }: { admin: VoiceAdmin; work: Starter; check: Check; jobs: Job[] }) {
  return (
    <Part title="Configuration" query={useQuery(parts(admin).configuration)}>
      {running => (
        <>
          <p>What the service runs with now. To change it, edit the file on its machine, then check and reload it here.</p>
          <CheckFile running={running} work={work} check={check} jobs={jobs} />
          <p>{running.localOnly ? "Local only: a profile that sends data off the machine is refused." : "Profiles may send data off the machine."}
            {" "}Transcription expects {running.vocabularyCount} {running.vocabularyCount === 1 ? "name or term" : "names and terms"}.</p>
          {running.kinds.map(kind => <Kind key={kind.kind} settings={kind} />)}
          <Defaults settings={running} />
        </>
      )}
    </Part>
  );
}

function Kind({ settings: { kind, selected, offered, profiles } }: { settings: KindSettings }) {
  const use = (name: string) => name === selected ? "In use" : offered.includes(name) ? "Offered to conversations" : "Not used";
  return (
    <section aria-label={kindName(kind)}>
      <h3>{kindName(kind)} <code>{kind}</code></h3>
      {!selected && <p>Off</p>}
      {profiles.map(profile => <ProfileDetails key={profile.name} kind={kind} profile={profile} use={use(profile.name)} />)}
    </section>
  );
}

const seconds = (ms?: number) => ms === undefined ? ms : `${ms / 1000} s`;

function facts(p: Profile): [string, string | undefined][] {
  return [
    ["Adapter", p.adapter],
    ["Model", p.model],
    ["Device", p.device],
    ["Key", p.credentialConfigured ? "Set on the server" : "None"],
    ["Voices", p.voices.map((voice, i) => i ? voice : `${voice} (the default)`).join(", ")],
    ["Pronunciations", p.pronunciationCount ? String(p.pronunciationCount) : ""],
    ["Longest wait", seconds(p.timeoutMs)],
    ["Threshold", p.threshold?.toString()],
    ["Shortest speech", seconds(p.minSpeechMs)],
    ["Pause", seconds(p.pauseMs)],
    ["Longest pause", seconds(p.maxPauseMs)],
  ].filter((fact): fact is [string, string] => !!fact[1]);
}

function ProfileDetails({ kind, profile, use }: { kind: string; profile: Profile; use: string }) {
  const { name, destination } = profile;
  return (
    <details>
      <summary>{name} <small>{profile.model} · {use}</small>{destination?.offHost && <small className="service-cloud"><Cloud aria-hidden size={14} /> Leaves the machine</small>}</summary>
      {destination && <p>{destinationWords(kind, destination)}.</p>}
      <dl>{facts(profile).map(([term, value]) => <div key={term}><dt>{term}</dt><dd>{value}</dd></div>)}</dl>
    </details>
  );
}

function Defaults({ settings }: { settings: Settings }) {
  const { options, progress, sensitivity, rate, quietHours } = defaultsFromWire(settings.defaults);
  const speaking = settings.kinds.find(({ kind }) => kind === "synthesis");
  const voice = speaking?.profiles.find(({ name }) => name === speaking.selected)?.voices.at(0);
  const chosen: [string, string | undefined][] = [
    ["Voice", voice],
    ["Speed", rate === undefined ? rate : `${Number(rate.toFixed(2))}×`],
    ["Style", options.preset && presetNames[options.preset]],
    ["Length", options.verbosity && verbosityNames[options.verbosity]],
    ["Tone", options.tone && toneNames[options.tone]],
    ["Code", options.code && codeNames[options.code]],
    ["While the agent works", progress && frequencyNames[progress]],
    ["Interrupting by talking", sensitivity && sensitivityNames[sensitivity]],
    ["Quiet hours", quietHours],
  ];
  const set = chosen.filter(([, value]) => value);
  return (
    <section aria-label="Voice defaults">
      <h3>Voice defaults</h3>
      <p>How a new conversation is spoken, until it is changed there.</p>
      {set.length ? <dl>{set.map(([term, value]) => <div key={term}><dt>{term}</dt><dd>{value}</dd></div>)}</dl> : <p>None are set.</p>}
    </section>
  );
}
