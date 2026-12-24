import { create, type MessageInitShape } from "@bufbuild/protobuf";
import { timestampFromDate } from "@bufbuild/protobuf/wkt";
import { Code, ConnectError, createRouterTransport, type Interceptor, type ServiceImpl } from "@connectrpc/connect";
import {
  AdminService, ConfigurationSchema, JobKind, JobSchema, JobState, ModelState, type Configuration, type Job, type ListModelsResponseSchema,
} from "@slop-factory/voice/admin";
import { VoiceAdmin } from "../voice_service/admin";

export const adminKey = "synthetic-admin-key-0123456789abcdef";

const ready = 3;
const failed = 4;
const here = { offHost: false, host: "" };

const kinds = [
  {
    kind: "transcription", selected: "whisper", profiles: [{
      name: "whisper", adapter: "whisper.cpp", model: "whisper-large-v3-turbo", destination: here, device: "gpu", timeoutMs: 30000,
    }],
  },
  {
    kind: "synthesis", selected: "kokoro", offered: ["studio"], profiles: [
      { name: "kokoro", adapter: "kokoro", model: "kokoro", destination: here, device: "cpu", voices: ["bf_emma", "af_heart"], pronunciationCount: 2, timeoutMs: 30000 },
      { name: "studio", adapter: "openai-compatible", model: "speech-1", destination: { offHost: true, host: "speech.example.test" }, credentialConfigured: true, voices: ["alloy"], timeoutMs: 30000 },
    ],
  },
  { kind: "speech_detection", selected: "silero", profiles: [{ name: "silero", adapter: "silero", model: "silero", destination: here, device: "cpu", threshold: 0.5, minSpeechMs: 100, pauseMs: 200, timeoutMs: 2000 }] },
  { kind: "turn_detection", profiles: [] },
  { kind: "summary", selected: "qwen", profiles: [{ name: "qwen", adapter: "pi", model: "qwen3:4b-instruct", destination: { offHost: false, host: "127.0.0.1:11434" }, timeoutMs: 10000 }] },
];

export const configuration = create(ConfigurationSchema, {
  localOnly: false, vocabularyCount: 3, kinds, defaults: { options: { preset: 1 }, rate: 1.1, quietHours: "22:00-07:00" },
});

// What the file has next: another voice, from elsewhere.
export const proposed: Configuration = create(ConfigurationSchema, {
  localOnly: false, vocabularyCount: 3, defaults: configuration.defaults,
  kinds: [kinds[0], { ...kinds[1], selected: "studio", offered: [] }, ...kinds.slice(2)],
});

export const models: MessageInitShape<typeof ListModelsResponseSchema> = {
  models: [
    { name: "kokoro", kind: "synthesis", adapter: "kokoro", state: ModelState.INSTALLED, sizeBytes: 375_000_000n, licence: "Apache-2.0", description: "Speaks English.", devices: ["cpu"], voices: ["bf_emma", "af_heart"], selectedBy: [{ kind: "synthesis", name: "kokoro" }] },
    { name: "smart-turn", kind: "turn_detection", adapter: "smart-turn", state: ModelState.INSTALLED, sizeBytes: 8_700_000n, licence: "BSD-2-Clause", description: "Tells whether a speaker has finished.", devices: ["cpu"] },
    { name: "whisper-large-v3-turbo", kind: "transcription", adapter: "whisper.cpp", state: ModelState.OUTDATED, sizeBytes: 1_624_555_275n, licence: "MIT", description: "Hears English well.", devices: ["cpu", "gpu"], selectedBy: [{ kind: "transcription", name: "whisper" }] },
    { name: "whisper-small", kind: "transcription", adapter: "whisper.cpp", state: ModelState.NOT_INSTALLED, sizeBytes: 190_000_000n, licence: "MIT", description: "Hears English on a CPU.", devices: ["cpu"] },
    { name: "from-before", state: ModelState.UNCATALOGUED },
  ],
  presets: [{ name: "listen-cpu", description: "Listen without a graphics card", models: ["smart-turn", "whisper-small"] }],
};

export const job = (kind: JobKind, state: JobState, rest: MessageInitShape<typeof JobSchema> = {}): Job =>
  create(JobSchema, { id: "job-1", kind, state, ...(state !== JobState.RUNNING && { finishedAt: timestampFromDate(new Date("2026-01-01T12:00:00Z")) }), ...rest });

export const refuse = (code: Code) => () => { throw new ConnectError("canary-raw-text", code); };

export interface BenchOptions {
  address?: string;
  secure?: boolean;
  // How long until the page asks again of itself.
  rest?: number;
}

// The test answers for Slop Voice.
export class ServiceBench {
  // Each call, and the key that came with it.
  readonly calls: { method: string; key: string | null; request: unknown }[] = [];
  // What is refused before any answer is looked for.
  gate: (key: string | null) => Code | undefined = key => key === adminKey ? undefined : Code.Unauthenticated;
  voiceAnswers = true;
  jobs: Job[] = [];
  answers: ServiceImpl<typeof AdminService> = {
    getHealth: () => ({
      ready: true, providers: [
        { component: { kind: "transcription", state: ready }, profile: "whisper", selected: true },
        { component: { kind: "synthesis", state: ready }, profile: "kokoro", selected: true },
        { component: { kind: "synthesis", state: failed, reason: "unauthorised" }, profile: "studio" },
        { component: { kind: "speech_detection", state: ready }, profile: "silero", selected: true },
        { component: { kind: "turn_detection", state: 1 } },
        { component: { kind: "summary", state: ready }, profile: "qwen", selected: true },
      ],
    }),
    getConfiguration: () => ({ configuration }),
    checkConfiguration: () => ({ configuration: proposed, needsRestart: ["listen"] }),
    getHardware: () => ({ graphicsCards: [{
      number: 1, vendor: "AMD", pciId: "1002:7550", memoryBytes: 17_095_983_104n, memoryUsedBytes: 4_294_967_296n, default: true, usedBy: [{ kind: "transcription", name: "whisper" }],
    }] }),
    listModels: () => models,
    listJobs: () => ({ jobs: this.jobs }),
    getJob: () => ({ job: this.jobs[0] }),
    cancelJob: () => ({ job: this.jobs[0] }),
    reloadConfiguration: refuse(Code.Internal),
    installModels: refuse(Code.Internal),
    verifyModels: refuse(Code.Internal),
    updateModels: refuse(Code.Internal),
    removeModels: refuse(Code.Internal),
  };
  readonly admin: VoiceAdmin;

  constructor({ rest = 100, ...options }: BenchOptions = {}) {
    this.admin = new VoiceAdmin({
      address: "https://voice.example.test", secure: true, ...options, pace: { job: 20, rest },
      voiceAnswers: () => Promise.resolve(this.voiceAnswers),
      connect: guard => ({
        // Made anew each time, as a test changes the answers.
        unary: (...call) => this.#serve(guard).unary(...call),
        stream: (...call) => this.#serve(guard).stream(...call),
      }),
    });
  }

  #serve(guard: Interceptor) {
    return createRouterTransport(({ service }) => { service(AdminService, this.answers); }, {
      transport: { interceptors: [guard, next => request => {
        const key = request.header.get("X-Slop-Voice-Admin-Secret");
        this.calls.push({ method: request.method.name, key, request: request.stream ? undefined : request.message });
        const refusal = this.gate(key);
        if (refusal !== undefined) return Promise.reject(new ConnectError("canary-raw-text", refusal));
        return next(request);
      }] },
    });
  }

  asked(method: string) {
    return this.calls.filter(call => call.method === method);
  }
}
