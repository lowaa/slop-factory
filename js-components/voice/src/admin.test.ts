import { afterEach, describe, expect, it, vi } from "vitest";
import { create, toBinary } from "@bufbuild/protobuf";
import { Code, ConnectError, createClient } from "@connectrpc/connect";
import { createConnectTransport } from "@connectrpc/connect-web";
import { AdminService, GetJobResponseSchema, JobState, ModelResult } from "@slop-factory/voice/admin";

afterEach(() => vi.unstubAllGlobals());

const client = () => createClient(AdminService, createConnectTransport({ baseUrl: "https://voice.example", useBinaryFormat: true }));

const json = (status: number, body: unknown) =>
  new Response(JSON.stringify(body), { status, headers: { "Content-Type": "application/json" } });

// What slop-voice/docs/administration.md promises, as the browser's client meets it.
describe("the administration client", () => {
  it("posts to a path of its own, with the key only where it was given", async () => {
    const fetch = vi.fn((_url: string, _init: RequestInit) => Promise.resolve(
      new Response(toBinary(GetJobResponseSchema, create(GetJobResponseSchema, {
        job: { id: "one", state: JobState.FAILED, outcomes: [{ model: "kokoro", result: ModelResult.FAILED, failure: "busy" }] },
      })), { headers: { "Content-Type": "application/proto" } })));
    vi.stubGlobal("fetch", fetch);

    const { job } = await client().getJob({ id: "one" }, { headers: { "X-Slop-Voice-Admin-Secret": "synthetic" } });
    await client().getJob({ id: "one" });

    expect(job?.state).toBe(JobState.FAILED);
    expect(job?.outcomes[0]).toMatchObject({ model: "kokoro", failure: "busy" });
    const keys = fetch.mock.calls.map(([url, init]) => {
      expect(url).toBe("https://voice.example/slopvoice.admin.v1.AdminService/GetJob");
      expect(init.method).toBe("POST");
      return new Headers(init.headers).get("X-Slop-Voice-Admin-Secret");
    });
    expect(keys).toEqual(["synthetic", null]);
  });

  const refusals: [string, () => Promise<Response>, Code][] = [
    ["administration being off", () => Promise.resolve(json(501, { code: "unimplemented" })), Code.Unimplemented],
    ["a method an older server lacks", () => Promise.resolve(new Response("404 page not found", { status: 404 })), Code.Unimplemented],
    ["an insecure connection", () => Promise.resolve(json(403, { code: "permission_denied" })), Code.PermissionDenied],
    ["a missing or wrong key", () => Promise.resolve(json(401, { code: "unauthenticated" })), Code.Unauthenticated],
    ["a request ID used twice", () => Promise.resolve(json(400, { code: "invalid_argument" })), Code.InvalidArgument],
    ["an invalid configuration", () => Promise.resolve(json(400, { code: "failed_precondition" })), Code.FailedPrecondition],
    ["a forgotten job", () => Promise.resolve(json(404, { code: "not_found" })), Code.NotFound],
    ["too many jobs", () => Promise.resolve(json(429, { code: "resource_exhausted" })), Code.ResourceExhausted],
    ["a service that is stopping", () => Promise.resolve(json(503, { code: "unavailable" })), Code.Unavailable],
  ];

  it.each(refusals)("tells %s by its code", async (_, fetch, want) => {
    vi.stubGlobal("fetch", fetch);
    const err = await client().getHealth({}).catch((e: unknown) => e);
    expect(ConnectError.from(err).code).toBe(want);
  });
});
