// What crosses between a page and Slop Voice, whatever carries it. The
// session knows only this file, so another transport can take Connect's place.

// Why a stream is opened: the first of a session, the next one before the
// last runs out, or after a loss.
export type OpenReason = "first" | "renewal" | "recovery";

export type ClientMessage =
  | { kind: "input_audio"; pcm: Uint8Array<ArrayBuffer> }
  | { kind: "end_of_input" }
  | { kind: "speak"; playbackId: string; reply: string; voice: string }
  | { kind: "stop_playback"; playbackId: string }
  | { kind: "playback_progress"; playbackId: string; playedSamples: number }
  | { kind: "heartbeat" };

export type PlaybackEndReason = "finished" | "stopped" | "interrupted" | "failed";

export type ServerMessage =
  | { kind: "ready"; heartbeatMs: number; renewAfterMs: number; maxUnconfirmedInputMs: number }
  | { kind: "input_progress"; receivedSamples: number }
  | { kind: "transcript"; utterance: number; text: string; final: boolean }
  | { kind: "input_failed"; utterance: number; reason: string }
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
  | { status: "ready" }
  | { status: "not_ready"; components: { kind: string; state: ComponentState; reason: string }[] }
  // The server or a gateway wants a sign-in or a secret.
  | { status: "refused" }
  // Nothing answered. A page whose address isn't in slop-voice's
  // allowed_origins sees this too, as does one whose gateway sends it to
  // another site to sign in: the browser hides those answers.
  | { status: "unreachable" };

export interface VoiceTransport {
  open(options: { reason: OpenReason; signal: AbortSignal }): VoiceStream;
  readiness(signal?: AbortSignal): Promise<Readiness>;
}
