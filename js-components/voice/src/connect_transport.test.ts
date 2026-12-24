import { afterEach, describe, expect, it, vi } from "vitest";
import { create, toBinary } from "@bufbuild/protobuf";
import { ConnectVoiceTransport } from "./connect_transport.ts";
import { ComponentState, GetReadinessResponseSchema } from "./gen/slopvoice/v1/voice_pb.ts";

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
