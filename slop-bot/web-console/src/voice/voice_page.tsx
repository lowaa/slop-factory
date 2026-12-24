import { useEffect, useLayoutEffect, useRef, useSyncExternalStore, type ReactNode } from "react";
import { useQuery } from "@tanstack/react-query";
import { Link, useRouter } from "@slop-factory/router";
import { microphoneHelp, type Readiness, type Sensitivity } from "@slop-factory/voice";
import Button from "@slop-factory/ui/button";
import HoldButton from "@slop-factory/ui/hold_button";
import LevelMeter from "@slop-factory/ui/level_meter";
import { MessagesSquare, Mic, MicOff, Square, VolumeX } from "lucide-react";
import { useRoute, validId } from "../routes";
import { useReadiness } from "./use_voice";
import { closed, type CancelDoubt, type DeskState, type VoiceDesk } from "./voice_desk";
import { VoiceMessages } from "./voice_messages";
import { VoiceQuestion } from "./voice_question";
import "./voice_page.scss";

function TextChat({ chat, children = "Type instead" }: { chat?: string; children?: ReactNode }) {
  return <Link className="voice-link" to="/" search={{ view: "chat", chat }}><MessagesSquare aria-hidden size={17} />{children}</Link>;
}

export function VoicePage({ desk }: { desk?: VoiceDesk }) {
  const { scope: { chat } } = useRoute();
  if (!desk) {
    return (
      <div className="voice-notice">
        <p>Voice isn’t set up for the address you opened Console at.</p>
        <TextChat chat={chat}>Go to Conversations</TextChat>
      </div>
    );
  }
  if (!chat) return <Latest desk={desk} />;
  if (!validId(chat)) return <p className="voice-notice" role="alert">Invalid conversation ID.</p>;
  return <Conversation desk={desk} id={chat} />;
}

// Opened from no chat in particular: the one last used, whatever it is about.
function Latest({ desk }: { desk: VoiceDesk }) {
  const router = useRouter();
  const { data, isError, refetch } = useQuery({
    queryKey: ["voice-home"], gcTime: 0,
    queryFn: async ({ signal }) => (await desk.chats.list({ recent: true }, signal)).chats.at(0)?.id ?? "",
  });
  useLayoutEffect(() => {
    if (data) void router.navigate({ to: "/", search: { view: "voice", chat: data }, replace: true });
  }, [data, router]);
  if (isError) return <p className="voice-notice" role="alert">Couldn’t find your last conversation. <Button onClick={() => void refetch()}>Retry</Button></p>;
  if (data !== "") return <output className="voice-notice">Opening your last conversation…</output>;
  return (
    <div className="voice-notice">
      <p>There is no conversation to talk to yet.</p>
      <TextChat>Start one in Conversations</TextChat>
    </div>
  );
}

function Conversation({ desk, id }: { desk: VoiceDesk; id: string }) {
  const state = useSyncExternalStore(desk.state.subscribe, desk.state.snapshot);
  const readiness = useReadiness(desk.readiness);
  useEffect(() => {
    desk.enter();
    return () => desk.leave();
  }, [desk]);
  useEffect(() => desk.select(id), [desk, id]);
  const { chat, problem, messages, question, doubtfulCancel } = state;
  if (problem) {
    return (
      <div className="voice-notice" role="alert">
        <p>{problem === "missing" ? "This conversation isn’t available any more." : "Couldn’t open the conversation."}</p>
        {problem === "unreachable" && <Button onClick={() => desk.retry()}>Try again</Button>}
        <TextChat>Go to Conversations</TextChat>
      </div>
    );
  }
  if (!chat) return <output className="voice-notice">Opening the conversation…</output>;
  return (
    <div className="voice-page">
      <header>
        <div>
          <strong>{chat.title}</strong>
          <small>{scopeName(chat.scope)}{state.following !== "live" && " · " + connecting[state.following]}</small>
        </div>
        {chat.working && !doubtfulCancel && <CancelTurn desk={desk} state={state} />}
      </header>
      <VoiceMessages key={id} chat={id} messages={messages} />
      <section className="voice-controls" aria-label="Talk">
        {question && <VoiceQuestion key={question.key + question.why} question={question}
          answer={text => desk.answer(question.key, text)} forget={() => desk.forget(question.key)} />}
        {doubtfulCancel && <DoubtfulCancel desk={desk} turn={doubtfulCancel} />}
        <Talk desk={desk} state={state} readiness={readiness} />
      </section>
    </div>
  );
}

function scopeName({ kind, target }: { kind: string; target: string }) {
  if (kind === "global") return "Global chat";
  return kind === "ticket" ? "Ticket #" + target : "Repository " + target;
}

const connecting: Record<DeskState["following"], string> = {
  connecting: "Connecting…", live: "", reconnecting: "Reconnecting…", offline: "Offline", unavailable: "No longer available",
};

function unavailable(readiness: Readiness | undefined) {
  switch (readiness?.status) {
    case undefined: return "Checking whether voice is ready…";
    case "not_ready":
      return readiness.components.some(({ state }) => state === "failed") ? "Voice isn’t working on the server right now. It comes back here by itself once it is fixed."
        : "Voice is getting ready. It starts here by itself.";
    case "refused": return "Slop Voice didn’t accept this browser. Sign in to it, then come back.";
    case "unreachable": return "Can’t reach Slop Voice. It comes back here by itself when it can be.";
    default: return undefined;
  }
}

const closures: Record<NonNullable<ReturnType<typeof closed>>, string> = {
  archived: "This conversation is archived. Unarchive it in Conversations to go on.",
  read_only: "This conversation’s workspace isn’t available, so it is read only.",
  gone: "This conversation isn’t available any more.",
};

// Out of the way of the button to talk, which it must not be mistaken for.
// It names the turn that is shown running, not one that begins under the finger.
function CancelTurn({ desk, state: { chat, cancelling } }: { desk: VoiceDesk; state: DeskState }) {
  const { id, title, turn, queued } = chat!;
  if (!turn) return null;
  return (
    <Button variant="danger" disabled={cancelling} onClick={() => void desk.cancelTurn({ chat: { id, title }, turn })}>
      Cancel turn{queued.length > 0 && ` and ${queued.length} waiting`}
    </Button>
  );
}

const cancelDoubts: Record<CancelDoubt, string> = {
  misheard: "That is what it sounded like, but it may have been misheard.",
  just_began: "This turn had only just begun as you spoke, so you may have meant the one before it.",
};

function DoubtfulCancel({ desk, turn }: { desk: VoiceDesk; turn: NonNullable<DeskState["doubtfulCancel"]> }) {
  const heading = useRef<HTMLHeadingElement>(null);
  useEffect(() => { heading.current?.focus(); }, []);
  return (
    <section className="voice-question" aria-labelledby="voice-cancel">
      <h2 id="voice-cancel" ref={heading} tabIndex={-1}>Cancel the agent’s turn?</h2>
      <p>{cancelDoubts[turn.why]} The agent stops what it is doing in “{turn.chat.title}”, and what waits behind it is dropped.</p>
      <div className="voice-actions">
        <Button onClick={() => desk.keepTurn()}>Keep it going</Button>
        <Button variant="primary" onClick={() => void desk.cancelTurn(turn)}>Yes, cancel it</Button>
      </div>
    </section>
  );
}

function Talk({ desk, state, readiness }: { desk: VoiceDesk; state: DeskState; readiness?: Readiness }) {
  const microphone = desk.microphoneProblem();
  const closure = closed(state);
  const blocked = closure ? closures[closure] : (microphone ? microphoneHelp[microphone] : state.voice === "open" ? undefined : unavailable(readiness));
  if (blocked) {
    return (
      <div className="voice-blocked">
        <output>{state.voice === "lost" && !closure && "The connection to Slop Voice was lost. "}{blocked}</output>
        {state.notice && <p>{state.notice}</p>}
        <TextChat chat={state.chat!.id} />
      </div>
    );
  }
  return (
    <>
      <output className="voice-status" data-talk={state.talk}>
        {state.talk === "listening" ? <Mic aria-hidden size={20} /> : <MicOff aria-hidden size={20} />}{doing(state)}
      </output>
      {state.notice && <p role="alert">{state.notice}</p>}
      {state.talk === "listening" && <Level desk={desk} />}
      {state.hands ? <HandsFree desk={desk} state={state} muted={state.hands.muted} /> : <PushToTalk desk={desk} state={state} readiness={readiness} />}
    </>
  );
}

function StopSpeaking({ desk }: { desk: VoiceDesk }) {
  return <Button onClick={() => desk.stopSpeaking()}><VolumeX aria-hidden size={18} />Stop speaking</Button>;
}

function PushToTalk({ desk, state, readiness }: { desk: VoiceDesk; state: DeskState; readiness?: Readiness }) {
  const asking = !!(state.question ?? state.doubtfulCancel);
  return (
    <>
      <div className="voice-buttons">
        {state.speaking && <StopSpeaking desk={desk} />}
        <HoldButton disabled={asking} onPress={() => desk.press()} onRelease={() => desk.release()} onCancel={() => desk.discard()}>
          <Mic aria-hidden size={22} />{state.talk === "off" ? "Hold to talk" : "Let go to send"}
        </HoldButton>
      </div>
      {!asking && <small>Slide off the button to discard.</small>}
      {readiness?.status === "ready" && readiness.handsFree && (
        <Button disabled={asking || state.transcribing || state.talk !== "off"} onClick={() => desk.startHandsFree()}>
          <Mic aria-hidden size={18} />Start hands-free
        </Button>
      )}
    </>
  );
}

const sensitivities: [Sensitivity, string][] = [
  ["off", "Off: use Stop speaking"], ["low", "Low: for noisy places"], ["normal", "Normal"], ["high", "High: for a quiet voice"],
];

function HandsFree({ desk, state, muted }: { desk: VoiceDesk; state: DeskState; muted: boolean }) {
  return (
    <>
      <div className="voice-buttons">
        {state.speaking && <StopSpeaking desk={desk} />}
        <Button variant={muted ? "primary" : "secondary"} onClick={() => desk.mute(!muted)}>
          {muted ? <Mic aria-hidden size={18} /> : <MicOff aria-hidden size={18} />}{muted ? "Unmute" : "Mute"}
        </Button>
        <Button onClick={() => desk.endHandsFree()}><Square aria-hidden size={18} />End hands-free</Button>
      </div>
      <label className="voice-sensitivity">
        Interrupting a reply by talking
        <select value={state.sensitivity} onChange={event => {
          const chosen = sensitivities.find(([value]) => value === event.target.value);
          if (chosen) desk.setSensitivity(chosen[0]);
        }}>
          {sensitivities.map(([value, name]) => <option key={value} value={value}>{name}</option>)}
        </select>
      </label>
    </>
  );
}

function Level({ desk }: { desk: VoiceDesk }) {
  return <LevelMeter label="Microphone level" level={useSyncExternalStore(desk.level.subscribe, desk.level.snapshot)} />;
}

function doingHandsFree({ hands, speaking, sensitivity, transcribing, sending, chat }: DeskState) {
  if (hands!.hearing) return "Hearing you";
  if (speaking) return sensitivity === "off" ? "Reading the reply aloud. You can’t be heard until it ends." : "Listening. Talk to interrupt the reply.";
  if (transcribing) return "Listening. Writing down what you said…";
  if (sending) return "Listening. Sending…";
  return chat!.working ? "Listening. The agent is working." : "Listening";
}

// The one thing that matters most now.
function doing(state: DeskState) {
  const { talk, question, doubtfulCancel, transcribing, sending, speaking, voice, chat, hands } = state;
  if (hands?.muted) return speaking ? "Muted. Reading the reply aloud." : "Muted. The microphone is off.";
  if (hands && talk === "listening") return doingHandsFree(state);
  if (talk === "listening") return "Listening";
  if (talk === "opening") return "Starting the microphone. Wait for “Listening”.";
  if (question ?? doubtfulCancel) return "Waiting for your answer. The microphone is off.";
  if (transcribing) return "Writing down what you said…";
  if (sending) return "Sending…";
  if (speaking) return "Reading the reply aloud. The microphone is off.";
  if (voice === "lost") return "The connection to Slop Voice was lost. Hold the button to connect again.";
  if (chat!.working) return "The agent is working. The microphone is off.";
  return "The microphone is off.";
}
