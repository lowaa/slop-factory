// What crosses between a page and Slop Voice, whatever carries it. The
// session knows only this file, so another transport can take Connect's place.

// Why a stream is opened: the first of a session, the next one before the
// last runs out, or after a loss.
export type OpenReason = "first" | "renewal" | "recovery";

// What a text to speak about is: an agent's finished reply, a message it sent
// while working, or what it wants to be allowed. announcement: the page's own
// short words, said as they are.
export type SpeechSource = "reply" | "progress" | "approval" | "announcement";

// How to put it. The server keeps none of it, so send it each time. A failure,
// a warning or a question is said whatever these are.
export type SpeechOptions = {
  preset?: "concise" | "coach" | "pair_programmer" | "status_only";
  verbosity?: "brief" | "normal" | "detailed";
  tone?: "neutral" | "friendly" | "formal";
  code?: "cue" | "described";
  names?: string[];
  moreDetail?: boolean;
};

export type Speech = { source: SpeechSource; text: string; options: SpeechOptions };

// What is about to be said. none: nothing is worth saying, and the playback
// ends as finished. unknown: this page is older than the server.
export type SpeechClass =
  | "none" | "decision" | "failure" | "blocker" | "warning" | "milestone" | "reply" | "announcement" | "unknown";

// How the microphone is used. push_to_talk: an utterance is all that is sent
// up to endInput. hands_free: the server hears where each turn begins and
// ends. dictation: text comes in pieces until endInput, for the user to edit
// and never to submit by itself.
export type Mode = "push_to_talk" | "hands_free" | "dictation";

// Something to ask the user about before acting on a transcript. unclear: it
// may have been misheard. corrected: one number was said and then another.
// critical: it seemed clear, but a command that is hard to undo names it.
export type Doubt = { words: string; reason: "unclear" | "corrected" | "critical" };

// How readily someone is heard over speech that is playing. off: not at all.
export type Sensitivity = "off" | "low" | "normal" | "high";

export type ClientMessage =
  | { kind: "input_audio"; pcm: Uint8Array<ArrayBuffer> }
  | { kind: "end_of_input" }
  | { kind: "discard_input" }
  | ({ kind: "speak"; playbackId: string; voice: string } & Speech)
  // over: someone talked over it, and the sound is gone in silentInMs.
  | { kind: "stop_playback"; playbackId: string; over?: { utterance: number; silentInMs: number } }
  | { kind: "set_sensitivity"; sensitivity: Sensitivity }
  | { kind: "playback_progress"; playbackId: string; playedSamples: number }
  | { kind: "heartbeat" };

export type PlaybackEndReason = "finished" | "stopped" | "interrupted" | "failed";

export type ServerMessage =
  | { kind: "ready"; heartbeatMs: number; renewAfterMs: number; maxUnconfirmedInputMs: number }
  | { kind: "input_progress"; receivedSamples: number }
  | { kind: "transcript"; utterance: number; text: string; final: boolean; doubts: Doubt[] }
  | { kind: "speech_started"; utterance: number }
  // lastSpeechSample counts from the stream's start.
  | { kind: "turn_ended"; utterance: number; lastSpeechSample: number | undefined }
  | { kind: "input_discarded"; utterance: number }
  | { kind: "input_failed"; utterance: number; reason: string }
  | { kind: "speech_prepared"; playbackId: string; speechClass: SpeechClass; fallback: string }
  | { kind: "speech_audio"; playbackId: string; pcm: Uint8Array }
  | { kind: "playback_ended"; playbackId: string; reason: PlaybackEndReason; failure: string }
  | { kind: "heartbeat" };

// lost: the connection went, or the server did. refused: the server or a
// gateway won't have this caller. limit: the stream lasted as long as it may.
// failed: anything else, which opening another stream may well repeat.
type StreamFailure = "lost" | "refused" | "limit" | "failed";

export class StreamError extends Error {
  readonly failure: StreamFailure;

  constructor(failure: StreamFailure, detail: string) {
    super(detail);
    this.name = "StreamError";
    this.failure = failure;
  }
}

export interface VoiceStream {
  send(message: ClientMessage): void;
  // Says that nothing more will be sent.
  finish(): void;
  // Ends by throwing a StreamError, or when the server is done.
  readonly messages: AsyncIterable<ServerMessage>;
}

export type ComponentState = "unconfigured" | "loading" | "ready" | "failed";

export type Readiness =
  // handsFree: it can tell when someone speaks, and when they have finished.
  | { status: "ready"; handsFree: boolean }
  | { status: "not_ready"; components: { kind: string; state: ComponentState; reason: string }[] }
  // The server or a gateway wants a sign-in or a secret.
  | { status: "refused" }
  // Nothing answered. A page whose address isn't in slop-voice's
  // allowed_origins sees this too, as does one whose gateway sends it to
  // another site to sign in: the browser hides those answers.
  | { status: "unreachable" };

export interface VoiceTransport {
  open(options: { mode: Mode; reason: OpenReason; signal: AbortSignal }): VoiceStream;
  readiness(signal?: AbortSignal): Promise<Readiness>;
}
