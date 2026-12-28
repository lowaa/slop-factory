import { useEffect, useRef, useState, useSyncExternalStore, type ReactNode } from "react";
import Button from "@slop-factory/ui/button";
import { CircleCheck, Hand, MessageCircleQuestion, Send, TriangleAlert } from "lucide-react";
import { BackToTalking } from "../back_to_talking";
import { blockage } from "../blockage";
import { canStartHandsFree, type DeskState } from "../desk";
import { Level } from "../hands_free_bar";
import { sensitivityNames } from "../setting_names";
import { findingsOf, type Finding } from "./findings";
import { SetupCheck, type CheckParts, type CheckState } from "./setup_check";
import { steps, type Step } from "./steps";
import "./setup_check.scss";

interface CheckProps {
  parts: CheckParts;
  // Whose settings are checked, and changed if the user wants.
  chat?: string;
}

export function SetupCheckPage({ parts, chat }: CheckProps) {
  const [check] = useState(() => new SetupCheck(parts, chat));
  useEffect(() => {
    check.start();
    return () => check.stop();
  }, [check]);
  const state = useSyncExternalStore(check.state.subscribe, check.state.snapshot);
  const step = steps.at(state.step);
  return (
    <div className="setup-check">
      <header>
        <BackToTalking chat={chat} />
        <span>{step ? `Step ${state.step + 1} of ${steps.length}` : "Result"}</span>
      </header>
      {step ? <StepView key={step.name} check={check} state={state} step={step} /> : <Result check={check} state={state} parts={parts} chat={chat} />}
    </div>
  );
}

// Each step begins at its heading, for a screen reader too.
function Heading({ children }: { children: ReactNode }) {
  const heading = useRef<HTMLHeadingElement>(null);
  useEffect(() => { heading.current?.focus({ preventScroll: true }); }, []);
  return <h2 ref={heading} tabIndex={-1}>{children}</h2>;
}

interface StepProps {
  check: SetupCheck;
  state: CheckState;
  step: Step;
}

function StepView({ check, state, step }: StepProps) {
  const desk = useSyncExternalStore(check.desk.state.subscribe, check.desk.state.snapshot);
  const blocked = obstacle(desk);
  const deaf = step.kind !== "listen" && !desk.hands;
  return (
    <>
      <section aria-label="What to do">
        <Heading>{step.title}</Heading>
        {state.step === 0 && <p>This takes about two minutes. You talk to a pretend chat: nothing reaches an agent or a ticket, and nothing you say is kept.</p>}
        <p>{step.tell}</p>
        {step.say && <p className="setup-check-say">“{step.say}”</p>}
        <p className="setup-check-should"><CircleCheck aria-hidden size={18} /><span><strong>If all is well:</strong> {step.should}</span></p>
        {!deaf && !blocked && <Happening check={check} state={state} step={step} desk={desk} />}
      </section>
      <footer>
        {blocked && <output>{blocked}</output>}
        {deaf && !blocked ? <StartMicrophone check={check} desk={desk} /> : <Actions check={check} state={state} step={step} disabled={!!blocked} />}
        <Button variant="ghost" onClick={() => check.skip()}>Skip this step</Button>
      </footer>
    </>
  );
}

// What keeps the check from going on. It agrees to nothing for the user.
function obstacle(desk: DeskState) {
  const { services } = desk.personal;
  if (services.destinations.some(({ agreed }) => !agreed)) return "This conversation uses a service that you haven’t allowed yet. Go back to talking, answer the question there, then come here again.";
  if (services.trouble.length) return `${services.trouble[0].name}, which you chose for this conversation, can’t be used right now. Choose another in the voice settings.`;
  return desk.voice === "open" ? undefined : blockage(desk) ?? "Connecting to Slop Voice…";
}

function StartMicrophone({ check, desk }: { check: SetupCheck; desk: DeskState }) {
  const { readiness, notice, microphone } = desk;
  if (readiness?.status === "ready" && !readiness.handsFree) {
    return (
      <>
        <p>This Slop Voice can’t listen hands-free, so the rest can’t be checked.</p>
        <Button variant="primary" onClick={() => check.finish()}>See the result</Button>
      </>
    );
  }
  return (
    <>
      {(microphone || notice) && <p role="alert">{blockage(desk) ?? notice}</p>}
      <Button variant="primary" disabled={!canStartHandsFree(desk)} onClick={() => check.desk.startHandsFree()}>Start the microphone</Button>
    </>
  );
}

const became = {
  sent: { icon: Send, label: "Sent" }, asked: { icon: MessageCircleQuestion, label: "Not sure, so it asks first" }, held: { icon: Hand, label: "Kept back, not sent" },
};

function Happening({ check, state, step, desk }: StepProps & { desk: DeskState }) {
  const { lines, tookMs, announced, sound } = state;
  return (
    <div className="setup-check-live">
      {step.kind !== "listen" && desk.talk === "listening" && <Level desk={check.desk} />}
      <output>{happening(state, step, desk)}</output>
      {lines.length > 0 && (
        <ul aria-label="What was heard">
          {lines.map(({ key, text, became: how }) => {
            const { icon: Icon, label } = became[how];
            return <li key={key}><Icon aria-hidden size={17} /><span><strong>{label}:</strong> “{text}”</span></li>;
          })}
        </ul>
      )}
      {step.kind === "switch" && announced && <p>It said: “{announced}”</p>}
      {step.kind === "talk" && sound === "silent" && <p role="alert">There was an answer, but no sound of it came.</p>}
      {step.kind === "talk" && tookMs !== undefined && <p>You waited {(tookMs / 1000).toFixed(1)} s for the answer.</p>}
    </div>
  );
}

const noSound = "No sound has come. That is a fault, and not your hearing.";

function happening(state: CheckState, { kind }: Step, desk: DeskState) {
  switch (kind) {
    case "listen": return playing(state, { playing: "It is playing. Listen to the end.", over: "How did it sound?" });
    case "stop": return state.stopped ? "“Stop” worked." : playing(state, {
      playing: "Now say “Stop”.", over: "It went on to the end. Tap Play again, and say “Stop” once you hear it.",
      cut: "It went quiet, but “Stop” wasn’t heard. Tap Play again for another try.",
    }) || "Listening. Tap Play first.";
    case "wait": return waiting(state);
    case "switch": return state.arrived ? "You are in Garden now." : hearing(desk);
    default: return hearing(desk);
  }
}

function playing({ sound }: CheckState, says: { playing: string; over: string; cut?: string }) {
  if (sound === "waiting") return "The reply is on its way…";
  if (sound === "silent") return noSound;
  return sound ? says[sound] ?? says.over : "";
}

function waiting({ wait, left, lines }: CheckState) {
  if (wait === "counting") return `Say nothing: ${left} s`;
  if (wait === "listening") return "Someone is still talking. Turn that off, and this goes on.";
  if (wait === "no") return "";
  const taken = lines.filter(({ became: how }) => how !== "held").length;
  if (!taken) return lines.length ? "Nothing was sent. What was heard was kept back." : "Nothing was sent.";
  return taken < lines.length ? "Some of this was taken for you:" : "This was taken for you:";
}

function hearing({ hands, transcribing, talk }: DeskState) {
  if (hands?.hearing) return "Hearing you";
  if (transcribing) return "Writing down what you said…";
  return talk === "listening" ? "Listening" : talk === "opening" ? "Starting the microphone…" : "";
}

function Actions(props: StepProps & { disabled: boolean }) {
  const { check, state: { lines, sound, wait, arrived }, step, disabled } = props;
  // Whether the answer can be heard is part of what is checked.
  const unanswered = step.kind === "talk" && lines.some(({ became: how }) => how === "sent") && (!sound || sound === "waiting" || sound === "playing");
  const next = (label = "Next") => <Button variant="primary" disabled={unanswered} onClick={() => check.next()}>{label}</Button>;
  switch (step.kind) {
    case "listen": return <AfterListening {...props} />;
    case "stop": return <AfterStopping {...props} />;
    case "talk": return lines.length ? next() : <Button onClick={() => check.next()}>It didn’t hear me</Button>;
    case "switch": return arrived ? next("See the result") : <Button onClick={() => check.next()}>It didn’t switch</Button>;
    default: return wait === "over" ? next() : <Button variant="primary" disabled={disabled || wait !== "no"} onClick={() => check.begin()}>Begin</Button>;
  }
}

function AfterListening({ check, state: { sound }, disabled }: StepProps & { disabled: boolean }) {
  const heard = sound === "playing" || sound === "over";
  return (
    <>
      <Button variant={sound ? "secondary" : "primary"} disabled={disabled || sound === "waiting"} onClick={() => check.play()}>{sound ? "Play again" : "Play"}</Button>
      {heard && (
        <>
          <Button onClick={() => check.next("smooth")}>Smooth</Button>
          <Button onClick={() => check.next("broken")}>Broken up</Button>
          <Button onClick={() => check.next("nothing")}>I heard nothing</Button>
        </>
      )}
      {sound === "silent" && <Button variant="primary" onClick={() => check.next("silent")}>Next</Button>}
    </>
  );
}

function AfterStopping({ check, state: { sound, stopped, misses }, disabled }: StepProps & { disabled: boolean }) {
  if (stopped) return <Button variant="primary" onClick={() => check.next()}>Next</Button>;
  const going = sound === "waiting" || sound === "playing";
  return (
    <>
      <Button variant="primary" disabled={disabled || going} onClick={() => check.play()}>{sound ? "Play again" : "Play"}</Button>
      {(misses > 0 || sound === "cut" || sound === "silent") && <Button onClick={() => check.next()}>{sound === "silent" ? "Next" : "It doesn’t stop"}</Button>}
    </>
  );
}

function summary(findings: Finding[], all: boolean) {
  if (!findings.length) return "Nothing was checked";
  const faults = findings.filter(({ good }) => !good).length;
  if (!faults) return all ? "Your setup works" : "What you checked works";
  return faults === 1 ? "One thing to improve" : `${faults} things to improve`;
}

function Result({ check, state: { measures, sensitivity }, parts, chat }: CheckProps & { check: SetupCheck; state: CheckState }) {
  const findings = findingsOf(measures, sensitivity).toSorted((a, b) => Number(a.good) - Number(b.good));
  return (
    <>
      <section aria-label="Result">
        <Heading>{summary(findings, steps.every(({ name }) => measures[name] !== undefined))}</Heading>
        <ul className="setup-check-findings">
          {findings.map(({ step, good, says, offer }) => (
            <li key={says} data-good={good} data-step={step}>
              {good ? <CircleCheck aria-label="Works" size={20} /> : <TriangleAlert aria-label="To improve" size={20} />}
              <div>
                <p>{says}</p>
                {offer && <Offer name={sensitivityNames[offer]} change={chat ? () => parts.settings.change(chat, { sensitivity: offer }) : undefined} />}
              </div>
            </li>
          ))}
        </ul>
        <p>None of this is kept once you leave.</p>
      </section>
      <footer>
        <Button variant={findings.some(({ good }) => !good) ? "primary" : "secondary"} onClick={() => check.again()}>Check again</Button>
      </footer>
    </>
  );
}

function Offer({ name, change }: { name: string; change?: () => void }) {
  const [changed, setChanged] = useState(false);
  const setting = `“Interrupting a reply by talking” to “${name}”`;
  if (!change) return <p>It would help to set {setting}, in a conversation’s voice settings.</p>;
  if (changed) return <output>Set for this conversation. You can change it back in the voice settings.</output>;
  return <Button onClick={() => {
    change();
    setChanged(true);
  }}>Set {setting}</Button>;
}
