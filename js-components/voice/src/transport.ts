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

export type Speech = {
  source: SpeechSource;
  text: string;
  options: SpeechOptions;
  // A synthesis profile that is offered. Without it, the selected one speaks.
  profile?: string;
  // How fast, from 0.5 to 2.
  rate?: number;
  // Words, and how to say them: what sounds like it, or /phonemes/.
  pronunciations?: Record<string, string>;
  // Of each destination the user has agreed to. Without its consent, nothing
  // is sent to another machine and the playback fails as "consent_needed".
  consents?: string[];
  // Of progress, say only what must be heard.
  noMilestone?: boolean;
};

// How to hear a conversation. The server keeps it for as long as a stream.
export type Listening = {
  // A transcription profile that is offered. Without it, the selected one.
  profile?: string;
  // Names that may be said. Few, as they can be heard in other words too.
  names?: string[];
  // As in Speech.
  consents?: string[];
};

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
// The rest are of all the words. brief: there was hardly any speech, so nobody
// may have said them, or they said another short word. made_up: they are what
// engines write for next to no speech.
export type Doubt = { words: string; reason: "unclear" | "corrected" | "critical" | "brief" | "made_up" };

// How readily someone is heard over speech that is playing. off: not at all.
export type Sensitivity = "off" | "low" | "normal" | "high";

// How a spoken prompt's turn went. awaited_user: the user held it up, as they
// were asked about it or were talking when the reply came. awaited_speech: other
// speech came before it. not_spoken: the reply wasn't heard.
export type TurnOutcome = "spoken" | "awaited_user" | "awaited_speech" | "not_spoken";

// TurnReport is how long each part took on the page's own clock, without what
// isn't known. It says nothing of which turn it was.
export type TurnReport = {
  input: "push_to_talk" | "hands_free";
  outcome: TurnOutcome;
  // From the last spoken sound to sending the prompt.
  speechToPromptMs?: number;
  // From there to having the whole reply.
  agentWaitMs?: number;
  // From there to the user hearing it.
  replyToAudioMs?: number;
};

export type ClientMessage =
  | { kind: "input_audio"; pcm: Uint8Array<ArrayBuffer> }
  | { kind: "end_of_input" }
  | { kind: "discard_input" }
  | ({ kind: "speak"; playbackId: string; voice: string } & Speech)
  // over: someone talked over it, and the sound is gone in silentInMs.
  | { kind: "stop_playback"; playbackId: string; over?: { utterance: number; silentInMs: number } }
  | { kind: "set_sensitivity"; sensitivity: Sensitivity }
  | ({ kind: "set_listening" } & Listening)
  | { kind: "playback_progress"; playbackId: string; playedSamples: number; outputDelayMs: number | undefined }
  // For the server's metrics alone, and only if it takes timings. afterMs is
  // since the playback was asked for.
  | { kind: "playback_audible"; playbackId: string; afterMs: number }
  | ({ kind: "turn_report" } & TurnReport)
  | { kind: "heartbeat" };

export type PlaybackEndReason = "finished" | "stopped" | "interrupted" | "failed";

export type ServerMessage =
  | { kind: "ready"; heartbeatMs: number; renewAfterMs: number; maxUnconfirmedInputMs: number; takesTimings: boolean }
  | { kind: "input_progress"; receivedSamples: number }
  // speechMs is how long there was speech, without the pauses, and levelDb how
  // loud that was, below the loudest there is, if known. sureToAnswer: it is a word
  // alone that is sure enough for an answer that the page expects, though unclear.
  | { kind: "transcript"; utterance: number; text: string; final: boolean; doubts: Doubt[]; speechMs?: number; levelDb?: number; sureToAnswer?: boolean }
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

// Choice is a configured provider that a conversation can use.
export type Choice = {
  // transcription, synthesis, speech_detection, turn_detection or summary.
  kind: string;
  name: string;
  model: string;
  // Used where nothing else is chosen.
  selected: boolean;
  state: ComponentState;
  reason: string;
  // The default first.
  voices: string[];
  pronounces: boolean;
  // How it differs from the others of its kind, in a few plain words. Blank
  // if nobody has said.
  inShort: string;
  // Set if it sends data to another machine. relayed: the host is the
  // server's own, but passes the data on.
  destination?: { host: string; relayed: boolean; consent: string };
};

// How often a page has milestones said. important: never.
export type ProgressFrequency = "important" | "some" | "all";

// What the server's configuration has a new conversation start with.
export type SpokenDefaults = {
  options: SpeechOptions;
  progress?: ProgressFrequency;
  sensitivity?: Sensitivity;
  rate?: number;
  // Such as "22:00-07:00", in the listener's own time.
  quietHours?: string;
};

export type Choices = { choices: Choice[]; defaults: SpokenDefaults };

// How a conversation began, to be named after.
export type Opening = {
  asked: string;
  // Names not to be mistaken for: at most 20, of 40 characters.
  taken: string[];
  // As in Speech.
  consents: string[];
};

export interface VoiceTransport {
  open(options: { mode: Mode; reason: OpenReason; signal: AbortSignal }): VoiceStream;
  readiness(signal?: AbortSignal): Promise<Readiness>;
  // Throws a StreamError if there is no answer.
  choices(signal?: AbortSignal): Promise<Choices>;
  // Names for a conversation, the most obvious first, in a model's own words.
  // None if there is no model for it, or it failed. Throws a StreamError if
  // there is no answer.
  suggestNames(opening: Opening, signal?: AbortSignal): Promise<string[]>;
}
