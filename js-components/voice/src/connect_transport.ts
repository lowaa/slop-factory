import { create, type MessageInitShape } from "@bufbuild/protobuf";
import { Code, ConnectError, createClient } from "@connectrpc/connect";
import { createConnectTransport } from "@connectrpc/connect-web";
import {
  type Choice as WireChoice,
  type Component as WireComponent,
  ComponentState as WireState,
  ConverseRequestSchema,
  type ConverseResponse,
  DoubtReason,
  Encoding,
  Mode as WireMode,
  OpenReason as WireReason,
  PlaybackEndReason as WireEnd,
  ProgressFrequency as WireFrequency,
  Sensitivity as WireSensitivity,
  SpeechClass as WireClass,
  SpeechCode,
  SpeechPreset,
  SpeechTone,
  SpeechVerbosity,
  TurnOutcome as WireOutcome,
  type SpokenDefaults as WireDefaults,
  VoiceService,
} from "./gen/slopvoice/v1/voice_pb.ts";
import { INPUT_RATE, OUTPUT_RATE } from "./pcm.ts";
import { PushQueue } from "./push_queue.ts";
import {
  type Choice,
  type Choices,
  type ClientMessage,
  type ComponentState,
  type Doubt,
  type Mode,
  type OpenReason,
  type Opening,
  type PlaybackEndReason,
  type Readiness,
  type Sensitivity,
  type ServerMessage,
  type SpeechClass,
  type SpeechOptions,
  type SpokenDefaults,
  StreamError,
  type TurnOutcome,
  type VoiceTransport,
} from "./transport.ts";

type Kind = MessageInitShape<typeof ConverseRequestSchema>["kind"];

const presets = {
  concise: SpeechPreset.CONCISE, coach: SpeechPreset.COACH, pair_programmer: SpeechPreset.PAIR_PROGRAMMER, status_only: SpeechPreset.STATUS_ONLY,
};
const verbosities = { brief: SpeechVerbosity.BRIEF, normal: SpeechVerbosity.NORMAL, detailed: SpeechVerbosity.DETAILED };
const tones = { neutral: SpeechTone.NEUTRAL, friendly: SpeechTone.FRIENDLY, formal: SpeechTone.FORMAL };
const codes = { cue: SpeechCode.CUE, described: SpeechCode.DESCRIBED };

const sensitivities: Record<Sensitivity, WireSensitivity> = {
  off: WireSensitivity.OFF, low: WireSensitivity.LOW, normal: WireSensitivity.NORMAL, high: WireSensitivity.HIGH,
};

const optionsToWire = ({ preset, verbosity, tone, code, names, moreDetail }: SpeechOptions) => ({
  preset: preset && presets[preset],
  verbosity: verbosity && verbosities[verbosity],
  tone: tone && tones[tone],
  code: code && codes[code],
  names,
  moreDetail,
});

const modes: Record<Mode, WireMode> = {
  push_to_talk: WireMode.PUSH_TO_TALK,
  hands_free: WireMode.HANDS_FREE,
  dictation: WireMode.DICTATION,
};

const reasons: Record<OpenReason, WireReason> = { first: WireReason.FIRST, renewal: WireReason.RENEWAL, recovery: WireReason.RECOVERY };

const outcomes: Record<TurnOutcome, WireOutcome> = {
  spoken: WireOutcome.SPOKEN, awaited_user: WireOutcome.AWAITED_USER, awaited_speech: WireOutcome.AWAITED_SPEECH, not_spoken: WireOutcome.NOT_SPOKEN,
};

// The wire's times are whole, and small enough for 32 bits.
const wholeMs = (ms: number | undefined) => ms === undefined ? undefined : Math.min(Math.round(ms), 0x7fffffff);

function toWire(m: ClientMessage): Kind {
  switch (m.kind) {
    case "input_audio":
      return { case: "inputAudio", value: { pcm: m.pcm } };
    case "end_of_input":
      return { case: "endOfInput", value: {} };
    case "discard_input":
      return { case: "discardInput", value: {} };
    case "speak":
      return {
        case: "speak",
        value: {
          playbackId: m.playbackId, voice: m.voice, options: optionsToWire(m.options),
          source: m.source === "progress" ? { case: m.source, value: { text: m.text, noMilestone: m.noMilestone } } : { case: m.source, value: { text: m.text } },
          profile: m.profile, rate: m.rate, pronunciations: m.pronunciations, consents: m.consents,
        },
      };
    case "set_listening":
      return { case: "setListening", value: { profile: m.profile, names: m.names, consents: m.consents } };
    case "stop_playback":
      return { case: "stopPlayback", value: { playbackId: m.playbackId, interruption: m.over && { utterance: BigInt(m.over.utterance), silentInMs: Math.round(m.over.silentInMs) } } };
    case "set_sensitivity":
      return { case: "setSensitivity", value: { sensitivity: sensitivities[m.sensitivity] } };
    case "playback_progress":
      return { case: "playbackProgress", value: { playbackId: m.playbackId, playedSamples: BigInt(m.playedSamples), outputDelayMs: m.outputDelayMs === undefined ? undefined : wholeMs(m.outputDelayMs) } };
    case "playback_audible":
      return { case: "playbackAudible", value: { playbackId: m.playbackId, afterMs: wholeMs(m.afterMs) } };
    case "turn_report":
      return {
        case: "turnReport",
        value: {
          input: modes[m.input], outcome: outcomes[m.outcome],
          speechToPromptMs: wholeMs(m.speechToPromptMs), agentWaitMs: wholeMs(m.agentWaitMs), replyToAudioMs: wholeMs(m.replyToAudioMs),
        },
      };
  }
  return { case: m.kind, value: {} };
}

const doubtReasons: Partial<Record<DoubtReason, Doubt["reason"]>> = {
  [DoubtReason.CORRECTED]: "corrected",
  [DoubtReason.CRITICAL]: "critical",
  [DoubtReason.BRIEF]: "brief",
  [DoubtReason.MADE_UP]: "made_up",
};

// A reason this page is too old to know is still one to ask.
function doubt({ words, reason }: { words: string; reason: DoubtReason }): Doubt {
  return { words, reason: doubtReasons[reason] ?? "unclear" };
}

const ends: Record<WireEnd, PlaybackEndReason> = {
  [WireEnd.UNSPECIFIED]: "failed",
  [WireEnd.FINISHED]: "finished",
  [WireEnd.STOPPED]: "stopped",
  [WireEnd.INTERRUPTED]: "interrupted",
  [WireEnd.FAILED]: "failed",
};

const classes: Record<WireClass, SpeechClass> = {
  [WireClass.UNSPECIFIED]: "unknown",
  [WireClass.NONE]: "none",
  [WireClass.DECISION]: "decision",
  [WireClass.FAILURE]: "failure",
  [WireClass.BLOCKER]: "blocker",
  [WireClass.WARNING]: "warning",
  [WireClass.MILESTONE]: "milestone",
  [WireClass.REPLY]: "reply",
  [WireClass.ANNOUNCEMENT]: "announcement",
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
        takesTimings: k.value.takesTimings,
      };
    case "inputProgress":
      return { kind: "input_progress", receivedSamples: Number(k.value.receivedSamples) };
    case "transcript":
      return { kind: "transcript", utterance: Number(k.value.utterance), text: k.value.text, final: k.value.final, doubts: k.value.doubts.map(doubt), speechMs: k.value.speechMs, levelDb: k.value.levelDb, sureToAnswer: k.value.sureToAnswer };
    case "speechStarted":
      return { kind: "speech_started", utterance: Number(k.value.utterance) };
    case "turnEnded": {
      const { utterance, lastSpeechSample } = k.value;
      return { kind: "turn_ended", utterance: Number(utterance), lastSpeechSample: lastSpeechSample === undefined ? undefined : Number(lastSpeechSample) };
    }
    case "inputDiscarded":
      return { kind: "input_discarded", utterance: Number(k.value.utterance) };
    case "inputFailed":
      return { kind: "input_failed", utterance: Number(k.value.utterance), reason: k.value.reason };
    case "speechPrepared":
      return { kind: "speech_prepared", playbackId: k.value.playbackId, speechClass: classes[k.value.speechClass] ?? "unknown", fallback: k.value.fallback };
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

export const componentFromWire = ({ kind, state, reason }: WireComponent) => ({ kind, state: states[state] ?? "failed", reason });

// keyOf is the name for a wire value, or undefined for none or a newer one.
function keyOf<K extends string>(names: Record<K, number>, value: number | undefined): K | undefined {
  for (const name in names) if (names[name] === value) return name;
  return undefined;
}

const frequencies = { important: WireFrequency.IMPORTANT, some: WireFrequency.SOME, all: WireFrequency.ALL };

const choiceFromWire = ({ kind, name, model, selected, state, reason, voices, pronounces, inShort, destination }: WireChoice): Choice => ({
  kind, name, model, selected, state: states[state] ?? "failed", reason, voices, pronounces, inShort,
  destination: destination && { host: destination.host, relayed: destination.relayed, consent: destination.consent },
});

// For the administration API too, whose messages have the same parts.
export const defaultsFromWire = (d: WireDefaults | undefined): SpokenDefaults => ({
  options: {
    preset: keyOf(presets, d?.options?.preset),
    verbosity: keyOf(verbosities, d?.options?.verbosity),
    tone: keyOf(tones, d?.options?.tone),
    code: keyOf(codes, d?.options?.code),
  },
  progress: keyOf(frequencies, d?.progress),
  sensitivity: keyOf(sensitivities, d?.sensitivity),
  rate: d?.rate || undefined,
  quietHours: d?.quietHours || undefined,
});

// ConnectVoiceTransport speaks slopvoice.v1 over a WebSocket. baseUrl is
// where Slop Voice is reached: "/" when it shares the page's address.
export class ConnectVoiceTransport implements VoiceTransport {
  readonly #client;

  constructor(baseUrl: string) {
    this.#client = createClient(VoiceService, createConnectTransport({ baseUrl, useBinaryFormat: true }));
  }

  open({ mode, reason, signal }: Parameters<VoiceTransport["open"]>[0]) {
    const requests = new PushQueue<MessageInitShape<typeof ConverseRequestSchema>>();
    requests.push({
      kind: {
        case: "start",
        value: {
          input: { encoding: Encoding.PCM_S16LE, sampleRate: INPUT_RATE },
          output: { encoding: Encoding.PCM_S16LE, sampleRate: OUTPUT_RATE },
          mode: modes[mode],
          reason: reasons[reason],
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

  async choices(signal?: AbortSignal): Promise<Choices> {
    try {
      const { choices, defaults } = await this.#client.getChoices({}, { signal, timeoutMs: 10_000 });
      return { choices: choices.map(choiceFromWire), defaults: defaultsFromWire(defaults) };
    } catch (err) {
      signal?.throwIfAborted();
      throw streamError(err);
    }
  }

  async suggestNames(opening: Opening, signal?: AbortSignal): Promise<string[]> {
    try {
      // Longer than the server gives its model.
      return (await this.#client.suggestNames(opening, { signal, timeoutMs: 15_000 })).names;
    } catch (err) {
      signal?.throwIfAborted();
      throw streamError(err);
    }
  }

  async readiness(signal?: AbortSignal): Promise<Readiness> {
    try {
      const { ready, components } = await this.#client.getReadiness({}, { signal, timeoutMs: 10_000 });
      const works = (kind: string) => components.some(c => c.kind === kind && c.state === WireState.READY);
      if (ready) return { status: "ready", handsFree: works("speech_detection") && works("turn_detection") };
      return { status: "not_ready", components: components.map(componentFromWire) };
    } catch (err) {
      signal?.throwIfAborted();
      const { code, rawMessage } = ConnectError.from(err);
      // An answer of another type isn't Slop Voice's: a gateway's sign-in page.
      const refused = code === Code.Unauthenticated || code === Code.PermissionDenied || /content type/i.test(rawMessage);
      return { status: refused ? "refused" : "unreachable" };
    }
  }
}
