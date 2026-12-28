import { useEffect, useId, useState } from "react";
import type { Choice } from "@slop-factory/voice";
import Button from "@slop-factory/ui/button";
import { Volume2 } from "lucide-react";
import { BackToTalking } from "./back_to_talking";
import { Choose } from "./choose";
import { NotSent } from "./not_sent";
import { going, sent, serviceKinds } from "./service_words";
import type { Chosen, Destination } from "./services";
import {
  codes, frequencies, presets, rates, sensitivities, tones, validQuietHours, verbosities, type Overrides,
} from "./settings";
import { codeNames, frequencyNames, presetHints, presetNames, sensitivityNames, toneNames, verbosityNames } from "./setting_names";
import { CheckLink } from "./setup_check/check_link";
import type { Desk, DeskState } from "./desk";
import { longestName, mostNames, mostPronunciations, namesIn, validSound, validWord } from "./names_and_sounds";
import "../chat.scss";
import "./voice_settings.scss";

interface Part {
  desk: Desk;
  state: DeskState;
  change: (change: Overrides) => void;
}

export function VoiceSettings({ desk, selected, state }: { desk: Desk; selected: string; state: DeskState }) {
  useEffect(() => desk.lookAgain(), [desk]);
  // What is typed is the field's own, so a reset begins them afresh.
  const [resets, setResets] = useState(0);
  // Fields take their first value as they are shown, which has to be this chat's.
  if (state.personal.chat !== selected) return null;
  const part = { desk, state, change: (change: Overrides) => desk.personalise(change) };
  return (
    <div className="chat"><div className="chat-form voice-chats voice-settings">
      <BackToTalking chat={selected} />
      <NotSent desk={desk} state={state} />
      <h2>Voice settings</h2>
      <p>For {state.chat ? <strong>{state.chat.title}</strong> : "this conversation"} alone, kept in this browser. Changes apply to what is said next. The replies on screen stay as they are.</p>
      <CheckLink chat={selected} />
      <Speaking {...part} />
      <Progress key={`progress ${selected} ${resets}`} {...part} />
      <Hearing {...part} />
      <Words key={`words ${selected} ${resets}`} {...part} />
      <Services {...part} />
      {state.personal.changed && <Button onClick={() => {
        desk.resetPersonal();
        setResets(resets + 1);
      }}>Back to the defaults</Button>}
    </div></div>
  );
}

function Speaking({ desk, state, change }: Part) {
  const { settings, services: { synthesis } } = state.personal;
  const voices = synthesis?.voices ?? [];
  const chosen = settings.voices[synthesis?.name ?? ""] ?? "";
  const speeds = rates.includes(settings.rate) ? rates : [...rates, settings.rate].toSorted((a, b) => a - b);
  return (
    <fieldset>
      <legend>How replies are spoken</legend>
      <Choose label="Style" value={settings.preset} names={presetNames} order={presets} change={preset => change({ preset })}
        hint={presetHints[settings.preset] + " Failures, warnings and questions for you are spoken in every style."} />
      <Choose label="Length" value={settings.verbosity} names={verbosityNames} order={verbosities} change={verbosity => change({ verbosity })} />
      <Choose label="Tone" value={settings.tone} names={toneNames} order={tones} change={tone => change({ tone })} />
      <Choose label="Code" value={settings.code} names={codeNames} order={codes} change={code => change({ code })} hint="Code itself is never read out." />
      {voices.length > 1 && (
        <Choose label="Voice" value={voices.includes(chosen) ? chosen : voices[0]} names={Object.fromEntries(voices.map(voice => [voice, voice]))} order={voices}
          change={voice => change({ voices: { ...settings.voices, [synthesis!.name]: voice } })} />
      )}
      <Choose label="Speed" value={String(settings.rate)} names={Object.fromEntries(speeds.map(rate => [rate, rate === 1 ? "Normal" : `${rate}×`]))}
        order={speeds.map(String)} change={rate => change({ rate: Number(rate) })} />
      <Button disabled={state.voice !== "open"} onClick={() => desk.sample()}><Volume2 aria-hidden size={18} />Hear a sample</Button>
      {state.notice && <p role="alert">{state.notice}</p>}
    </fieldset>
  );
}

function Progress({ state, change }: Part) {
  const { settings } = state.personal;
  return (
    <fieldset>
      <legend>While the agent works</legend>
      <Choose label="Progress" value={settings.progress} names={frequencyNames} order={frequencies} change={progress => change({ progress })}
        hint="Only for what you asked for by voice, while this page is open." />
      <Signals on={settings.signals} change={signals => change({ signals })} />
      <QuietHours hours={settings.quietHours} change={quietHours => change({ quietHours })} />
    </fieldset>
  );
}

function Signals({ on, change }: { on: boolean; change: (on: boolean) => void }) {
  const id = useId();
  return (
    <>
      <label className="voice-check">
        <input type="checkbox" checked={on} aria-describedby={id} onChange={event => change(event.target.checked)} />
        Say that it heard you and is working
      </label>
      <small id={id}>A soft sound once what you said is sent, and a few words while there is no answer yet.</small>
    </>
  );
}

const usualHours = "22:00-07:00";

function QuietHours({ hours, change }: { hours: string; change: (hours: string) => void }) {
  const [typed, setTyped] = useState(hours || usualHours);
  const [from, until] = typed.split("-");
  const set = (next: string) => {
    setTyped(next);
    if (validQuietHours(next)) change(next);
  };
  return (
    <>
      <label className="voice-check">
        <input type="checkbox" checked={!!hours} onChange={event => change(event.target.checked && validQuietHours(typed) ? typed : "")} />
        Quiet hours
      </label>
      {hours && (
        <div className="voice-hours">
          <label>From<input type="time" required value={from} onChange={event => set(`${event.target.value}-${until}`)} /></label>
          <label>Until<input type="time" required value={until} onChange={event => set(`${from}-${event.target.value}`)} /></label>
        </div>
      )}
      <small>By this device’s clock. Nothing is spoken unless you ask for it, warnings and questions included. They are on screen.</small>
      {!validQuietHours(typed) && <p role="alert">Choose two different times.</p>}
    </>
  );
}

function Hearing({ state, change }: Part) {
  return (
    <fieldset>
      <legend>When you talk</legend>
      <Choose label="Interrupting a reply by talking" value={state.personal.settings.sensitivity} names={sensitivityNames} order={sensitivities}
        change={sensitivity => change({ sensitivity })} hint="Hands-free only." />
    </fieldset>
  );
}

function Words({ state, change }: Part) {
  const { settings, services: { synthesis } } = state.personal;
  const [names, setNames] = useState(() => settings.names.join("\n"));
  const { unusable } = namesIn(names);
  const id = useId();
  return (
    <fieldset>
      <legend>Names and words</legend>
      <div className="voice-setting">
        <label htmlFor={id}>Names to listen for, one to a line</label>
        <textarea id={id} rows={3} value={names} aria-describedby={id + "hint"} onChange={event => {
          setNames(event.target.value);
          change({ names: namesIn(event.target.value).names });
        }} />
        <small id={id + "hint"}>Up to {mostNames}, of {longestName} characters. Only what is often misheard: each one makes it likelier to be heard in other words too.</small>
        {unusable.length > 0 && <p role="alert">Not used: {unusable.map(name => `“${name}”`).join(" ")}. A name is one to four words of letters and digits.</p>}
      </div>
      <Pronunciations all={settings.pronunciations} change={pronunciations => change({ pronunciations })} />
      {synthesis && !synthesis.pronounces && Object.keys(settings.pronunciations).length > 0 && <small>{synthesis.name} doesn’t use these.</small>}
    </fieldset>
  );
}

function Pronunciations({ all, change }: { all: Record<string, string>; change: (all: Record<string, string>) => void }) {
  const [word, setWord] = useState("");
  const [sounds, setSounds] = useState("");
  const [problem, setProblem] = useState("");
  const entries = Object.entries(all);
  const add = () => {
    const [said, like] = [word.trim(), sounds.trim()];
    if (!validWord(said)) return setProblem("Give one word, without spaces.");
    if (!validSound(like)) return setProblem("Write how it sounds in plain English letters, such as “engine x”. Digits and accents can’t be used.");
    change({ ...all, [said]: like });
    setWord("");
    setSounds("");
    setProblem("");
  };
  return (
    <>
      <h3>How to say a word</h3>
      {entries.length > 0 && (
        <ul className="voice-pronunciations">
          {entries.map(([said, like]) => (
            <li key={said}>
              <span><strong>{said}</strong> as “{like}”</span>
              <Button aria-label={`Remove ${said}`} onClick={() => change(Object.fromEntries(entries.filter(([one]) => one !== said)))}>Remove</Button>
            </li>
          ))}
        </ul>
      )}
      {entries.length < mostPronunciations && (
        <form className="voice-pronounce" onSubmit={event => {
          event.preventDefault();
          add();
        }}>
          <label>Word<input required maxLength={longestName} value={word} onChange={event => setWord(event.target.value)} /></label>
          <label>Sounds like<input required maxLength={80} placeholder="koober netties" value={sounds} onChange={event => setSounds(event.target.value)} /></label>
          <Button type="submit">Add</Button>
        </form>
      )}
      {problem && <p role="alert">{problem}</p>}
    </>
  );
}

const states: Partial<Record<Choice["state"], string>> = { failed: " (not working)", loading: " (loading)" };

function Service({ kind, label, state, change }: Part & { kind: Chosen; label: string }) {
  const { settings, choices } = state.personal;
  const all = choices?.choices.filter(choice => choice.kind === kind) ?? [];
  const chosen = settings[kind];
  const names = Object.fromEntries(all.map(({ name, model, inShort, selected, state: is, destination }) =>
    [selected ? "" : name, `${name}${inShort ? ": " + inShort : ", " + model}${destination ? ", to " + destination.host : ""}${selected ? " (default)" : ""}${states[is] ?? ""}`]));
  // Chosen by name, though it has become the default or is gone.
  if (!(chosen in names)) names[chosen] = all.some(({ name }) => name === chosen) ? `${chosen} (default for now)` : chosen ? `${chosen} (no longer offered)` : "None";
  const used = all.find(({ name, selected }) => chosen ? name === chosen : selected);
  return (
    <Choose label={label} value={chosen} names={names} order={Object.keys(names)} change={name => change({ [kind]: name })}
      hint={used?.inShort && `Uses ${used.model}.`} />
  );
}

function Services(part: Part) {
  const { desk, state: { personal: { services: { destinations, summary }, choices } } } = part;
  return (
    <fieldset>
      <legend>Services</legend>
      {!choices && <output>Asking Slop Voice what it offers…</output>}
      {choices && (
        <>
          <Service {...part} kind="transcription" label="Writes down what you say" />
          <Service {...part} kind="synthesis" label="Speaks" />
          <p>{summary ? `${summary.name} (${summary.model}) shortens replies for speech.` : "Nothing shortens replies, so only what needs you is read out of them."}</p>
          <h3>Where your words go</h3>
          {destinations.length === 0 ? <p>Nowhere: everything stays on the machine that Slop Voice is on.</p> : (
            <ul className="voice-destinations">{destinations.map(to => <Goes key={to.consent} to={to} desk={desk} />)}</ul>
          )}
        </>
      )}
    </fieldset>
  );
}

function Goes({ to, desk }: { to: Destination; desk: Desk }) {
  return (
    <li>
      <span><strong>{serviceKinds[to.kind]}, {to.service}:</strong> {sent[to.kind]} {going(to)}.</span>
      {to.agreed ? <Button aria-label={`Stop allowing ${to.service}`} onClick={() => desk.disallow(to.consent)}>Stop allowing</Button> : <small>Not allowed yet</small>}
    </li>
  );
}
