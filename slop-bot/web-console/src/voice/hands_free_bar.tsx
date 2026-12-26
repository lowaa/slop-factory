import { useSyncExternalStore } from "react";
import Button from "@slop-factory/ui/button";
import LevelMeter from "@slop-factory/ui/level_meter";
import { Mic, MicOff, VolumeX, X } from "lucide-react";
import type { DeskState, VoiceDesk } from "./voice_desk";
import "./hands_free_bar.scss";

const useLevel = (desk: VoiceDesk) => useSyncExternalStore(desk.level.subscribe, desk.level.snapshot);

export function Level({ desk }: { desk: VoiceDesk }) {
  return <LevelMeter label="Microphone level" level={useLevel(desk)} />;
}

// How the microphone looks. idle: it isn't muted, and nobody is heard now.
function micState({ hands, talk, speaking, personal }: DeskState) {
  if (hands!.muted) return "muted";
  return talk === "listening" && (hands!.hearing || !speaking || personal.settings.sensitivity !== "off") ? "on" : "idle";
}

// The page's status in a word or two. Nothing says that it is listening: the
// microphone and its level do.
function inBrief(state: DeskState) {
  const { hands, talk, command, question, doubtfulCancel } = state;
  if (hands!.muted) return "Muted";
  if (hands!.hearing) return undefined;
  if (talk === "opening") return "Starting…";
  if (talk === "paused") return "Asking, not listening";
  if (talk === "off" && (command ?? question ?? doubtfulCancel)) return "Answer on screen";
  return busyWith(state);
}

function busyWith({ speaking, personal, command, question, transcribing, seeking, sending, chat }: DeskState) {
  if (speaking && (command ?? question) && personal.settings.sensitivity !== "off") return "“Stop” only";
  if (speaking) return personal.settings.sensitivity === "off" ? "Speaking, not listening" : "Speaking";
  if (command ?? question) return "Your answer?";
  if (transcribing) return "Writing…";
  if (seeking) return "Looking…";
  if (sending) return "Sending…";
  return chat!.working ? "Working…" : undefined;
}

function Pulse({ desk }: { desk: VoiceDesk }) {
  return <span className="hands-free-pulse" style={{ transform: `scale(${1 + 0.35 * useLevel(desk)})` }} />;
}

export function StopSpeaking({ desk }: { desk: VoiceDesk }) {
  return <Button aria-label="Stop speaking" title="Stop speaking" onClick={() => desk.stopSpeaking()}><VolumeX aria-hidden size={20} /></Button>;
}

// A hands-free conversation in one line. status says all of it to a screen
// reader, as the line hardly uses words.
export function HandsFreeBar({ desk, state, status }: { desk: VoiceDesk; state: DeskState; status: string }) {
  const mic = micState(state);
  const { muted } = state.hands!;
  const word = inBrief(state);
  const label = muted ? "Unmute" : "Mute";
  return (
    <div className="hands-free" data-mic={mic}>
      <output className="hands-free-status">{status}</output>
      <button type="button" className="hands-free-mic" aria-label={label} title={label} onClick={() => desk.mute(!muted)}>
        {mic === "on" && <Pulse desk={desk} />}
        {muted || state.talk === "off" ? <MicOff aria-hidden size={22} /> : <Mic aria-hidden size={22} />}
      </button>
      {mic === "on" && <Level desk={desk} />}
      <span className="hands-free-word" aria-hidden>{word}</span>
      {state.speaking && <StopSpeaking desk={desk} />}
      <Button variant="ghost" aria-label="End hands-free" title="End hands-free" onClick={() => desk.endHandsFree()}><X aria-hidden size={22} /></Button>
    </div>
  );
}
