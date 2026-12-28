import { afterEach, describe, expect, it, vi } from "vitest";
import { create, fromBinary, toBinary } from "@bufbuild/protobuf";
import { ConnectVoiceTransport } from "./connect_transport.ts";
import { StreamError } from "./transport.ts";
import {
  ComponentState, GetChoicesResponseSchema, GetReadinessResponseSchema, ProgressFrequency, Sensitivity, SpeechPreset, SpeechTone, SuggestNamesRequestSchema, SuggestNamesResponseSchema,
} from "./gen/slopvoice/v1/voice_pb.ts";

afterEach(() => vi.unstubAllGlobals());

const answer = (body: BodyInit | null, status: number, type: string) => () =>
  Promise.resolve(new Response(body, { status, headers: { "Content-Type": type } }));

const works = (...kinds: string[]) => toBinary(GetReadinessResponseSchema, create(GetReadinessResponseSchema, {
  ready: true, components: kinds.map(kind => ({ kind, state: ComponentState.READY })),
}));

// Streams are covered against the real server, in slop-voice/e2e.
describe("readiness", () => {
  const cases: [string, () => Promise<Response>, unknown][] = [
    ["what works for push-to-talk alone", answer(works("transcription", "speech_detection"), 200, "application/proto"), { status: "ready", handsFree: false }],
    ["what works hands-free too", answer(works("speech_detection", "turn_detection"), 200, "application/proto"), { status: "ready", handsFree: true }],
    // {components: [{kind: "a", state: LOADING}]}
    ["what isn't", answer(Uint8Array.of(18, 5, 10, 1, 97, 16, 2), 200, "application/proto"),
      { status: "not_ready", components: [{ kind: "a", state: "loading", reason: "" }] }],
    ["a missing secret", answer(null, 401, "text/plain"), { status: "refused" }],
    ["a gateway's refusal", answer("no", 403, "text/html"), { status: "refused" }],
    ["a gateway's sign-in page", answer("<html>", 200, "text/html"), { status: "refused" }],
    ["nothing answering", () => Promise.reject(new TypeError("Failed to fetch")), { status: "unreachable" }],
    ["a gateway with nothing behind it", answer("bad gateway", 502, "text/html"), { status: "unreachable" }],
  ];

  it.each(cases)("tells %s", async (_, fetch, want) => {
    vi.stubGlobal("fetch", fetch);
    expect(await new ConnectVoiceTransport("https://voice.example").readiness()).toEqual(want);
  });
});

describe("names for a conversation", () => {
  const opening = { asked: "Tell me about Mars", taken: ["Venus"], consents: ["summary>api.example"] };

  it("are asked for with what it must keep away from", async () => {
    const bodies: Uint8Array[] = [];
    vi.stubGlobal("fetch", (url: string, init: RequestInit) => {
      expect(url).toMatch(/\/SuggestNames$/);
      bodies.push(init.body as Uint8Array);
      return answer(toBinary(SuggestNamesResponseSchema, create(SuggestNamesResponseSchema, { names: ["Mars", "Mars facts"] })), 200, "application/proto")();
    });
    expect(await new ConnectVoiceTransport("https://voice.example").suggestNames(opening)).toEqual(["Mars", "Mars facts"]);
    expect(fromBinary(SuggestNamesRequestSchema, bodies[0])).toMatchObject(opening);
  });

  it("are a failure when nobody answers, and an abort when nobody waits", async () => {
    vi.stubGlobal("fetch", () => Promise.reject(new TypeError("Failed to fetch")));
    const transport = new ConnectVoiceTransport("https://voice.example");
    await expect(transport.suggestNames(opening)).rejects.toBeInstanceOf(StreamError);
    await expect(transport.suggestNames(opening, AbortSignal.abort())).rejects.toMatchObject({ name: "AbortError" });
  });
});

describe("choices", () => {
  it("are what is offered and where it sends data", async () => {
    vi.stubGlobal("fetch", answer(toBinary(GetChoicesResponseSchema, create(GetChoicesResponseSchema, {
      choices: [
        { kind: "synthesis", name: "here", model: "m", selected: true, state: ComponentState.READY, voices: ["amy", "bob"], pronounces: true, inShort: "faster" },
        { kind: "synthesis", name: "cloud", model: "n", state: ComponentState.FAILED, reason: "unreachable", destination: { host: "api.example", consent: "synthesis>api.example" } },
      ],
      defaults: {
        options: { preset: SpeechPreset.COACH, tone: SpeechTone.FORMAL }, progress: ProgressFrequency.SOME, sensitivity: Sensitivity.LOW, rate: 1.5, quietHours: "22:00-07:00",
      },
    })), 200, "application/proto"));
    expect(await new ConnectVoiceTransport("https://voice.example").choices()).toEqual({
      choices: [
        { kind: "synthesis", name: "here", model: "m", selected: true, state: "ready", reason: "", voices: ["amy", "bob"], pronounces: true, inShort: "faster" },
        { kind: "synthesis", name: "cloud", model: "n", selected: false, state: "failed", reason: "unreachable", voices: [], pronounces: false, inShort: "",
          destination: { host: "api.example", relayed: false, consent: "synthesis>api.example" } },
      ],
      defaults: { options: { preset: "coach", tone: "formal" }, progress: "some", sensitivity: "low", rate: 1.5, quietHours: "22:00-07:00" },
    });
  });

  it("have no defaults that the server doesn't give", async () => {
    vi.stubGlobal("fetch", answer(null, 200, "application/proto"));
    expect(await new ConnectVoiceTransport("https://voice.example").choices()).toEqual({ choices: [], defaults: { options: {} } });
  });

  it("say so when there is no answer", async () => {
    vi.stubGlobal("fetch", () => Promise.reject(new TypeError("Failed to fetch")));
    await expect(new ConnectVoiceTransport("https://voice.example").choices()).rejects.toBeInstanceOf(StreamError);
  });
});
