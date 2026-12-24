import { afterEach, describe, expect, it, vi } from "vitest";
import { ConnectVoiceTransport } from "./connect_transport.ts";

afterEach(() => vi.unstubAllGlobals());

const answer = (body: BodyInit | null, status: number, type: string) => () =>
  Promise.resolve(new Response(body, { status, headers: { "Content-Type": type } }));

// Streams are covered against the real server, in slop-voice/e2e.
describe("readiness", () => {
  const cases: [string, () => Promise<Response>, unknown][] = [
    // GetReadinessResponse{ready: true}
    ["ready", answer(Uint8Array.of(8, 1), 200, "application/proto"), { status: "ready" }],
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
