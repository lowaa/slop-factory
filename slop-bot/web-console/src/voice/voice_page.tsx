import { useEffect, useLayoutEffect, useSyncExternalStore, type ReactNode } from "react";
import { useQuery } from "@tanstack/react-query";
import { Link, useRouter } from "@slop-factory/router";
import { microphoneHelp, type Readiness } from "@slop-factory/voice";
import Button from "@slop-factory/ui/button";
import HoldButton from "@slop-factory/ui/hold_button";
import LevelMeter from "@slop-factory/ui/level_meter";
import { MessagesSquare, Mic, VolumeX } from "lucide-react";
import { useRoute, validId } from "../routes";
import { useReadiness } from "./use_voice";
import type { DeskState, VoiceDesk } from "./voice_desk";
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
  const { chat, problem, messages, question } = state;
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
        <strong>{chat.title}</strong>
        <small>{scopeName(chat.scope)}{state.following !== "live" && " · " + connecting[state.following]}</small>
      </header>
      <VoiceMessages key={id} chat={id} messages={messages} />
      <section className="voice-controls" aria-label="Talk">
        {question && <VoiceQuestion key={question.key + question.why} question={question}
          answer={text => desk.answer(question.key, text)} forget={() => desk.forget(question.key)} />}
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
    case "ready": return undefined;
    case "not_ready":
      return readiness.components.some(({ state }) => state === "failed") ? "Voice isn’t working on the server right now. It comes back here by itself once it is fixed."
        : "Voice is getting ready. It starts here by itself.";
    case "refused": return "Slop Voice didn’t accept this browser. Sign in to it, then come back.";
    case "unreachable": return "Can’t reach Slop Voice. It comes back here by itself when it can be.";
  }
}

// What would keep even a working voice from this chat.
function closed({ chat, following }: DeskState) {
  if (chat!.archived) return "This conversation is archived. Unarchive it in Conversations to go on.";
  if (chat!.workspaceUnavailable) return "This conversation’s workspace isn’t available, so it is read only.";
  return following === "unavailable" ? "This conversation isn’t available any more." : undefined;
}

function Talk({ desk, state, readiness }: { desk: VoiceDesk; state: DeskState; readiness?: Readiness }) {
  const microphone = desk.microphoneProblem();
  const blocked = closed(state) ?? (microphone ? microphoneHelp[microphone] : state.voice === "open" ? undefined : unavailable(readiness));
  if (blocked) {
    return (
      <div className="voice-blocked">
        <output>{state.voice === "lost" && !closed(state) && "The connection to Slop Voice was lost. "}{blocked}</output>
        {state.notice && <p>{state.notice}</p>}
        <TextChat chat={state.chat!.id} />
      </div>
    );
  }
  return (
    <>
      <output className="voice-status" data-talk={state.talk}>{doing(state)}</output>
      {state.notice && <p role="alert">{state.notice}</p>}
      {state.talk === "listening" && <Level desk={desk} />}
      <div className="voice-buttons">
        {state.speaking && <Button onClick={() => desk.stopSpeaking()}><VolumeX aria-hidden size={18} />Stop speaking</Button>}
        <HoldButton disabled={!!state.question} onPress={() => desk.press()} onRelease={() => desk.release()} onCancel={() => desk.discard()}>
          <Mic aria-hidden size={22} />{state.talk === "off" ? "Hold to talk" : "Let go to send"}
        </HoldButton>
      </div>
      {!state.question && <small>Slide off the button to discard.</small>}
    </>
  );
}

function Level({ desk }: { desk: VoiceDesk }) {
  return <LevelMeter label="Microphone level" level={useSyncExternalStore(desk.level.subscribe, desk.level.snapshot)} />;
}

// The one thing that matters most now.
function doing({ talk, question, transcribing, sending, speaking, voice, chat }: DeskState) {
  if (talk === "listening") return "Listening";
  if (talk === "opening") return "Starting the microphone. Wait for “Listening”.";
  if (question) return "Waiting for your answer. The microphone is off.";
  if (transcribing) return "Writing down what you said…";
  if (sending) return "Sending…";
  if (speaking) return "Reading the reply aloud. The microphone is off.";
  if (voice === "lost") return "The connection to Slop Voice was lost. Hold the button to connect again.";
  if (chat!.working) return "The agent is working. The microphone is off.";
  return "The microphone is off.";
}
