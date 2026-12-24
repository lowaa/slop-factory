import { useEffect, useLayoutEffect, useSyncExternalStore, type ReactNode } from "react";
import { useQuery } from "@tanstack/react-query";
import { Link, useRouter } from "@slop-factory/router";
import { microphoneHelp, type Readiness } from "@slop-factory/voice";
import Button from "@slop-factory/ui/button";
import HoldButton from "@slop-factory/ui/hold_button";
import LevelMeter from "@slop-factory/ui/level_meter";
import { ChevronDown, MessagesSquare, Mic, VolumeX } from "lucide-react";
import type { Ticket } from "../../../webapi/gen/slopbot/web/v1/web_pb";
import { useRoute, validId } from "../routes";
import { ChatSwitcher, NewVoiceChat } from "./chat_switcher";
import { CommandCard } from "./command_card";
import { useReadiness } from "./use_voice";
import type { DeskState, VoiceDesk } from "./voice_desk";
import { VoiceMessages } from "./voice_messages";
import { VoiceQuestion } from "./voice_question";
import { scopeName } from "./wording";
import "./voice_page.scss";

function TextChat({ chat, children = "Type instead" }: { chat?: string; children?: ReactNode }) {
  return <Link className="voice-link" to="/" search={{ view: "chat", chat }}><MessagesSquare aria-hidden size={17} />{children}</Link>;
}

export function VoicePage({ desk, tickets }: { desk?: VoiceDesk; tickets: Ticket[] }) {
  const { scope: { chat, panel } } = useRoute();
  if (!desk) {
    return (
      <div className="voice-notice">
        <p>Voice isn’t set up for the address you opened Console at.</p>
        <TextChat chat={chat}>Go to Conversations</TextChat>
      </div>
    );
  }
  if (!chat) return panel === "new" ? <NewVoiceChat tickets={tickets} /> : <Latest desk={desk} />;
  if (!validId(chat)) return <p className="voice-notice" role="alert">Invalid conversation ID.</p>;
  return <Conversation desk={desk} id={chat} tickets={tickets} />;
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
      <Link className="voice-link" to="/" search={{ view: "voice", panel: "new" }}>Start one</Link>
    </div>
  );
}

function useDesk(desk: VoiceDesk, id: string) {
  const router = useRouter();
  useEffect(() => {
    desk.enter({
      go: chat => { void router.navigate({ to: "/", search: { view: "voice", chat } }); },
      showList: chat => { void router.navigate({ to: "/", search: { view: "voice", chat, panel: "history" } }); },
    });
    return () => desk.leave();
  }, [desk, router]);
  useEffect(() => desk.select(id), [desk, id]);
  return useSyncExternalStore(desk.state.subscribe, desk.state.snapshot);
}

function Conversation({ desk, id, tickets }: { desk: VoiceDesk; id: string; tickets: Ticket[] }) {
  const state = useDesk(desk, id);
  const { scope: { panel } } = useRoute();
  if (panel === "new") return <NewVoiceChat tickets={tickets} chat={id} />;
  if (panel === "history") return <ChatSwitcher desk={desk} selected={id} state={state} />;
  return <Open desk={desk} id={id} state={state} />;
}

function Open({ desk, id, state }: { desk: VoiceDesk; id: string; state: DeskState }) {
  const readiness = useReadiness(desk.readiness);
  const { chat, problem, messages } = state;
  if (problem) {
    return (
      <div className="voice-notice" role="alert">
        <p>{problem === "missing" ? "This conversation isn’t available any more." : "Couldn’t open the conversation."}</p>
        {problem === "unreachable" && <Button onClick={() => desk.retry()}>Try again</Button>}
        <Link className="voice-link" to="/" search={{ view: "voice", chat: id, panel: "history" }}>Choose another</Link>
      </div>
    );
  }
  if (!chat) return <output className="voice-notice">Opening the conversation…</output>;
  return (
    <div className="voice-page">
      <header>
        <Link to="/" search={{ view: "voice", chat: id, panel: "history" }} aria-label={`${chat.title}. Change conversation`}>
          <strong>{chat.title}</strong>
          <small>{scopeName(chat.scope)}{state.following !== "live" && " · " + connecting[state.following]}</small>
          <ChevronDown aria-hidden size={20} />
        </Link>
      </header>
      <VoiceMessages key={id} chat={id} messages={messages} />
      <section className="voice-controls" aria-label="Talk">
        <Asked desk={desk} state={state} />
        <output className="voice-announcement">{state.announcement}</output>
        <Talk desk={desk} state={state} readiness={readiness} />
      </section>
    </div>
  );
}

function Asked({ desk, state: { command, question } }: { desk: VoiceDesk; state: DeskState }) {
  if (command) return <CommandCard key={"command" + command.key} question={command} board={desk.switchboard} unlock={() => desk.unlock()} />;
  if (!question) return null;
  return (
    <VoiceQuestion key={question.key + question.why} question={question} revise={text => desk.revise(question.key, text)}
      answer={text => desk.answer(question.key, text)} forget={() => desk.forget(question.key)} />
  );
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
  return <Controls desk={desk} state={state} />;
}

function Controls({ desk, state }: { desk: VoiceDesk; state: DeskState }) {
  const open = state.command ?? state.question;
  return (
    <>
      <output className="voice-status" data-talk={state.talk}>{doing(state)}</output>
      {state.notice && <p role="alert">{state.notice}</p>}
      {state.talk === "listening" && <Level desk={desk} />}
      <div className="voice-buttons">
        {state.speaking && <Button onClick={() => desk.stopSpeaking()}><VolumeX aria-hidden size={18} />Stop speaking</Button>}
        <HoldButton disabled={!!open && !open.aloud} onPress={() => desk.press()} onRelease={() => desk.release()} onCancel={() => desk.discard()}>
          <Mic aria-hidden size={22} />{(state.talk === "off" ? "Hold to " : "Let go to ") + (open ? "answer" : state.talk === "off" ? "talk" : "send")}
        </HoldButton>
      </div>
      {!open && <small>Slide off the button to discard.</small>}
    </>
  );
}

function Level({ desk }: { desk: VoiceDesk }) {
  return <LevelMeter label="Microphone level" level={useSyncExternalStore(desk.level.subscribe, desk.level.snapshot)} />;
}

// The one thing that matters most now.
function doing({ talk, question, command, transcribing, sending, seeking, speaking, reading, voice, chat }: DeskState) {
  if (talk === "listening") return "Listening";
  if (talk === "opening") return "Starting the microphone. Wait for “Listening”.";
  if (transcribing) return "Writing down what you said…";
  if (command || question) return "Waiting for your answer. The microphone is off.";
  if (seeking) return "Looking for the conversation…";
  if (sending) return "Sending…";
  if (speaking) return reading ? "Reading the reply aloud. The microphone is off." : "Speaking. The microphone is off.";
  if (voice === "lost") return "The connection to Slop Voice was lost. Hold the button to connect again.";
  if (chat!.working) return "The agent is working. The microphone is off.";
  return "The microphone is off.";
}
