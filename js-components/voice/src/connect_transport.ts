import { create, type MessageInitShape } from "@bufbuild/protobuf";
import { Code, ConnectError, createClient } from "@connectrpc/connect";
import { createConnectTransport } from "@connectrpc/connect-web";
import {
  ComponentState as WireState,
  ConverseRequestSchema,
  type ConverseResponse,
  Encoding,
  PlaybackEndReason as WireEnd,
  VoiceService,
} from "./gen/slopvoice/v1/voice_pb.ts";
import { INPUT_RATE, OUTPUT_RATE } from "./pcm.ts";
import { PushQueue } from "./push_queue.ts";
import {
  type ClientMessage,
  type ComponentState,
  type PlaybackEndReason,
  type Readiness,
  type ServerMessage,
  StreamError,
  type VoiceTransport,
} from "./transport.ts";

type Kind = MessageInitShape<typeof ConverseRequestSchema>["kind"];

function toWire(m: ClientMessage): Kind {
  switch (m.kind) {
    case "input_audio":
      return { case: "inputAudio", value: { pcm: m.pcm } };
    case "end_of_input":
      return { case: "endOfInput", value: {} };
    case "speak":
      return { case: "speak", value: { playbackId: m.playbackId, voice: m.voice, source: { case: "reply", value: { text: m.reply } } } };
    case "stop_playback":
      return { case: "stopPlayback", value: { playbackId: m.playbackId } };
    case "playback_progress":
      return { case: "playbackProgress", value: { playbackId: m.playbackId, playedSamples: BigInt(m.playedSamples) } };
  }
  return { case: m.kind, value: {} };
}

const ends: Record<WireEnd, PlaybackEndReason> = {
  [WireEnd.UNSPECIFIED]: "failed",
  [WireEnd.FINISHED]: "finished",
  [WireEnd.STOPPED]: "stopped",
  [WireEnd.INTERRUPTED]: "interrupted",
  [WireEnd.FAILED]: "failed",
};

// Undefined for a kind that this page is too old to know.
function fromWire({ kind: k }: ConverseResponse): ServerMessage | undefined {
  switch (k.case) {
    case "ready":
      return {
        kind: "ready",
        heartbeatMs: k.value.heartbeatSeconds * 1000,
        renewAfterMs: k.value.renewAfterSeconds * 1000,
        maxUnconfirmedInputMs: k.value.maxUnconfirmedInputMs,
      };
    case "inputProgress":
      return { kind: "input_progress", receivedSamples: Number(k.value.receivedSamples) };
    case "transcript":
      return { kind: "transcript", utterance: Number(k.value.utterance), text: k.value.text, final: k.value.final };
    case "inputFailed":
      return { kind: "input_failed", utterance: Number(k.value.utterance), reason: k.value.reason };
    case "speechAudio":
      return { kind: "speech_audio", playbackId: k.value.playbackId, pcm: k.value.pcm };
    case "playbackEnded":
      return { kind: "playback_ended", playbackId: k.value.playbackId, reason: ends[k.value.reason] ?? "failed", failure: k.value.failure };
    case "heartbeat":
      return { kind: "heartbeat" };
    default:
      return undefined;
  }
}

function streamError(err: unknown): StreamError {
  const e = ConnectError.from(err);
  switch (e.code) {
    case Code.Unauthenticated:
    case Code.PermissionDenied:
      return new StreamError("refused", e.rawMessage);
    case Code.Aborted:
      return new StreamError("limit", e.rawMessage);
    // The connection failing, the server stopping, or either side falling silent.
    case Code.Unavailable:
    case Code.Canceled:
    case Code.DeadlineExceeded:
      return new StreamError("lost", e.rawMessage);
    default:
      return new StreamError("failed", e.rawMessage);
  }
}

const states: Record<WireState, ComponentState> = {
  [WireState.UNSPECIFIED]: "failed",
  [WireState.UNCONFIGURED]: "unconfigured",
  [WireState.LOADING]: "loading",
  [WireState.READY]: "ready",
  [WireState.FAILED]: "failed",
};

// ConnectVoiceTransport speaks slopvoice.v1 over a WebSocket. baseUrl is
// where Slop Voice is reached: "/" when it shares the page's address.
export class ConnectVoiceTransport implements VoiceTransport {
  readonly #client;

  constructor(baseUrl: string) {
    this.#client = createClient(VoiceService, createConnectTransport({ baseUrl, useBinaryFormat: true }));
  }

  open({ signal }: Parameters<VoiceTransport["open"]>[0]) {
    const requests = new PushQueue<MessageInitShape<typeof ConverseRequestSchema>>();
    requests.push({
      kind: {
        case: "start",
        value: {
          input: { encoding: Encoding.PCM_S16LE, sampleRate: INPUT_RATE },
          output: { encoding: Encoding.PCM_S16LE, sampleRate: OUTPUT_RATE },
        },
      },
    });
    const responses = this.#client.converse(requests, { signal });
    return {
      send: (m: ClientMessage) => requests.push(create(ConverseRequestSchema, { kind: toWire(m) })),
      finish: () => requests.finish(),
      messages: (async function* () {
        try {
          for await (const response of responses) {
            const m = fromWire(response);
            if (m) yield m;
          }
        } catch (err) {
          throw streamError(err);
        } finally {
          requests.finish();
        }
      })(),
    };
  }

  async readiness(signal?: AbortSignal): Promise<Readiness> {
    try {
      const { ready, components } = await this.#client.getReadiness({}, { signal, timeoutMs: 10_000 });
      if (ready) return { status: "ready" };
      return { status: "not_ready", components: components.map(c => ({ kind: c.kind, state: states[c.state] ?? "failed", reason: c.reason })) };
    } catch (err) {
      signal?.throwIfAborted();
      const { code, rawMessage } = ConnectError.from(err);
      // An answer of another type isn't Slop Voice's: a gateway's sign-in page.
      const refused = code === Code.Unauthenticated || code === Code.PermissionDenied || /content type/i.test(rawMessage);
      return { status: refused ? "refused" : "unreachable" };
    }
  }
}
