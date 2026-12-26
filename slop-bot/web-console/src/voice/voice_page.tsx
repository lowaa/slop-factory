import { useCallback, useEffect, useLayoutEffect, useRef, useSyncExternalStore, type ReactNode } from "react";
import { useQuery } from "@tanstack/react-query";
import { Link, useRouter } from "@slop-factory/router";
import { microphoneHelp, type Readiness } from "@slop-factory/voice";
import Button from "@slop-factory/ui/button";
import HoldButton from "@slop-factory/ui/hold_button";
import LevelMeter from "@slop-factory/ui/level_meter";
import { ChevronDown, MessagesSquare, Mic, MicOff, Settings2, Square, VolumeX } from "lucide-react";
import type { Ticket } from "../../../webapi/gen/slopbot/web/v1/web_pb";
import { useRoute, validId } from "../routes";
import { ChatSwitcher, NewVoiceChat } from "./chat_switcher";
import { Announcement, Renamable } from "./rename";
import { CommandCard } from "./command_card";
import { Choose } from "./choose";
import { HeldBack } from "./held_words";
import { deaf } from "./services";
import { sensitivityNames } from "./setting_names";
import { sensitivities } from "./settings";
import { useReadiness } from "./use_voice";
import { closed, type CancelDoubt, type DeskState, type VoiceDesk } from "./voice_desk";
import { CloudMark, VoiceConsent } from "./voice_consent";
import { VoiceMessages, type ReadAloud } from "./voice_messages";
import { VoiceQuestion } from "./voice_question";
import { VoiceSettings } from "./voice_settings";
import { VoiceText, VoiceUnsure } from "./voice_text";
import { scopeName } from "./wording";
import "./voice_page.scss";

function TextChat({ chat, children = "Open in Conversations" }: { chat?: string; children?: ReactNode }) {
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
  useEffect(() => desk.setAway(!!panel), [desk, panel]);
  if (panel === "new") return <NewVoiceChat tickets={tickets} chat={id} />;
  if (panel === "settings") return <VoiceSettings desk={desk} selected={id} state={state} />;
  if (panel === "history") return <ChatSwitcher desk={desk} selected={id} state={state} />;
  return <Open desk={desk} id={id} state={state} />;
}

function Open({ desk, id, state }: { desk: VoiceDesk; id: string; state: DeskState }) {
  useReadiness(desk.readiness);
  const readiness = desk.ready();
  const read = useCallback<ReadAloud>((message, how) => desk.readAloud(message, how), [desk]);
  const { chat, problem, messages, doubtfulCancel, command, question } = state;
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
    <div className="voice-page" data-asking={asking(state)}>
      <header>
        <Renamable key={id} desk={desk} chat={chat} label="Rename conversation">
          <Link to="/" search={{ view: "voice", chat: id, panel: "history" }} aria-label={`${chat.title}. Change conversation`}>
            <strong>{chat.title}</strong>
            <small>{scopeName(chat.scope)}{state.following !== "live" && " · " + connecting[state.following]}</small>
            <ChevronDown aria-hidden size={20} />
          </Link>
        </Renamable>
        {chat.working && !doubtfulCancel && <CancelTurn desk={desk} state={state} />}
        <Link className="voice-link" to="/" search={{ view: "voice", chat: id, panel: "settings" }} aria-label="Voice settings"><Settings2 aria-hidden size={20} /></Link>
      </header>
      <VoiceMessages key={id} chat={id} messages={messages} told={state.told} unspoken={state.unspoken}
        read={read} readable={state.voice === "open" && state.talk === "off"} />
      <section className="voice-controls" aria-label="Talk">
        {state.unsure && <VoiceUnsure desk={desk} />}
        <Asked desk={desk} state={state} />
        <HeldBack desk={desk} held={state.held} />
        {doubtfulCancel && <DoubtfulCancel desk={desk} turn={doubtfulCancel} />}
        <Announcement desk={desk} state={state} />
        <Talk desk={desk} state={state} readiness={readiness} />
        {!command && !question && !closed(state) && <VoiceText desk={desk} state={state} />}
        <CloudMark state={state} />
      </section>
    </div>
  );
}

// Muted, a question is answered on screen, so nothing says what to say.
function Asked({ desk, state: { command, question, hands } }: { desk: VoiceDesk; state: DeskState }) {
  const handsFree = !!hands;
  if (command) {
    return <CommandCard key={"command" + command.key} question={hands?.muted ? { ...command, aloud: false } : command} board={desk.switchboard}
      unlock={() => desk.unlock()} handsFree={handsFree} />;
  }
  if (!question) return null;
  return (
    <VoiceQuestion key={question.key + question.why} question={hands?.muted ? { ...question, aloud: false } : question} revise={text => desk.revise(question.key, text)}
      answer={text => desk.answer(question.key, text)} forget={() => desk.forget(question.key)} handsFree={handsFree} />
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
    case "unreachable": return "Can’t reach Slop Voice. It may be down, need you to sign in again, or not allow this address. This page keeps trying.";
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

// What keeps the user from talking, if anything does.
function blockage(desk: VoiceDesk, state: DeskState, readiness?: Readiness) {
  const closure = closed(state);
  if (closure) return closures[closure];
  const voice = state.voice === "open" ? undefined : unavailable(readiness);
  if (state.cutOff) return `Can’t reach Slop-bot${voice ? " or Slop Voice" : ""}. The agent goes on with its work, and this page keeps trying.`;
  const microphone = desk.microphoneProblem();
  if (microphone) return microphoneHelp[microphone];
  return voice && (state.voice === "lost" ? "The connection to Slop Voice was lost. " : "") + voice;
}

function Talk({ desk, state, readiness }: { desk: VoiceDesk; state: DeskState; readiness?: Readiness }) {
  const blocked = blockage(desk, state, readiness);
  if (blocked) {
    return (
      <div className="voice-blocked">
        <output>{blocked}</output>
        {state.notice && <p>{state.notice}</p>}
        <TextChat chat={state.chat!.id} />
      </div>
    );
  }
  const { services, declined } = state.personal;
  const deafness = deaf(services);
  if (deafness === "consent") return <VoiceConsent desk={desk} state={state} />;
  const consenting = !declined && services.destinations.some(({ agreed }) => !agreed);
  return (
    <>
      <Trouble desk={desk} state={state} />
      {consenting && <VoiceConsent desk={desk} state={state} />}
      <Paused desk={desk} state={state} />
      {!deafness && <Controls desk={desk} state={state} readiness={readiness} />}
    </>
  );
}

const troubles = { gone: "isn’t offered by Slop Voice any more", failed: "isn’t working right now", loading: "is still loading" };

// A service the user chose is never swapped for another behind their back.
function Trouble({ desk, state: { chat, personal: { services: { trouble } } } }: { desk: VoiceDesk; state: DeskState }) {
  if (!trouble.length) return null;
  return (
    <div className="voice-blocked" role="alert">
      {trouble.map(({ kind, name, why }) => (
        <p key={kind}>{name}, which you chose to {kind === "transcription" ? "write down what you say" : "speak"}, {troubles[why]}. {kind === "synthesis" && "Replies stay on screen."}</p>
      ))}
      <Button onClick={() => desk.lookAgain()}>Check again</Button>
      <Link className="voice-link" to="/" search={{ view: "voice", chat: chat!.id, panel: "settings" }}>Choose another</Link>
    </div>
  );
}

function Paused({ desk, state: { personal: { quiet } } }: { desk: VoiceDesk; state: DeskState }) {
  if (!quiet) return null;
  return <p className="voice-paused"><span>Quiet hours: nothing is spoken until {quiet.until}, warnings and questions included.</span> <Button onClick={() => desk.speakAnyway()}>Speak anyway</Button></p>;
}

function Controls({ desk, state, readiness }: { desk: VoiceDesk; state: DeskState; readiness?: Readiness }) {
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

const asking = ({ command, question, doubtfulCancel }: DeskState) => !!(command ?? question ?? doubtfulCancel);

function StopSpeaking({ desk }: { desk: VoiceDesk }) {
  return <Button onClick={() => desk.stopSpeaking()}><VolumeX aria-hidden size={18} />Stop speaking</Button>;
}

function PushToTalk({ desk, state, readiness }: { desk: VoiceDesk; state: DeskState; readiness?: Readiness }) {
  const open = state.command ?? state.question;
  return (
    <>
      <div className="voice-buttons">
        {state.speaking && <StopSpeaking desk={desk} />}
        <HoldButton disabled={!!state.doubtfulCancel || (!!open && !open.aloud)} onPress={() => desk.press()} onRelease={() => desk.release()} onCancel={() => desk.discard()}>
          <Mic aria-hidden size={22} />{(state.talk === "off" ? "Hold to " : "Let go to ") + (open ? "answer" : state.talk === "off" ? "talk" : "send")}
        </HoldButton>
      </div>
      {!asking(state) && <small>Slide off the button to discard.</small>}
      {readiness?.status === "ready" && readiness.handsFree && (
        <Button disabled={asking(state) || state.transcribing || state.talk !== "off"} onClick={() => desk.startHandsFree()}>
          <Mic aria-hidden size={18} />Start hands-free
        </Button>
      )}
    </>
  );
}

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
      {!asking(state) && (
        <Choose label="Interrupting a reply by talking" value={state.personal.settings.sensitivity} names={sensitivityNames} order={sensitivities}
          change={sensitivity => desk.personalise({ sensitivity })} />
      )}
    </>
  );
}

function Level({ desk }: { desk: VoiceDesk }) {
  return <LevelMeter label="Microphone level" level={useSyncExternalStore(desk.level.subscribe, desk.level.snapshot)} />;
}

function doingHandsFree({ hands, speaking, reading, personal, transcribing, sending, seeking, chat, command, question }: DeskState) {
  if (hands!.hearing) return "Hearing you";
  if (speaking && (command ?? question)) return "Asking. Only “stop” or “cancel” is heard until it has been read.";
  if (speaking) return personal.settings.sensitivity === "off" ? `${reading ? "Reading the reply aloud" : "Speaking"}. You can’t be heard until it ends.` : `Listening. Talk to interrupt${reading ? " the reply" : ""}.`;
  if (command ?? question) return "Listening for your answer";
  if (transcribing) return "Listening. Writing down what you said…";
  if (seeking) return "Listening. Looking for the conversation…";
  if (sending) return "Listening. Sending…";
  return chat!.working ? "Listening. The agent is working." : "Listening";
}

function doingMuted({ speaking, reading }: DeskState) {
  if (speaking) return reading ? "Muted. Reading the reply aloud." : "Muted. Speaking.";
  return "Muted. The microphone is off.";
}

// What the page is busy with, the most pressing first.
function busy({ transcribing, command, question, doubtfulCancel, seeking, sending, hands, speaking, talk }: DeskState) {
  if (transcribing) return "Writing down what you said…";
  const open = command ?? question;
  if (talk === "paused" || (open?.aloud && hands && !hands.muted && speaking)) return "Asking. Not listening until the question has been read.";
  if (open ?? doubtfulCancel) return "Waiting for your answer. The microphone is off.";
  if (seeking) return "Looking for the conversation…";
  return sending ? "Sending…" : undefined;
}

// The one thing that matters most now.
function doing(state: DeskState) {
  const { talk, speaking, reading, voice, recovered, chat, hands } = state;
  if (hands?.muted) return doingMuted(state);
  if (talk === "listening") return hands ? doingHandsFree(state) : "Listening";
  if (talk === "opening") return "Starting the microphone. Wait for “Listening”.";
  const doingNow = busy(state);
  if (doingNow) return doingNow;
  if (speaking) return reading ? "Reading the reply aloud. The microphone is off." : "Speaking. The microphone is off.";
  if (voice === "lost") return "The connection to Slop Voice was lost. Reconnecting…";
  if (recovered) return "Connected again. The microphone is off until you turn it on.";
  if (chat!.working) return "The agent is working. The microphone is off.";
  return "The microphone is off.";
}
