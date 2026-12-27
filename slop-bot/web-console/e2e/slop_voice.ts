import { execFile, execFileSync, spawn, type ChildProcess } from "node:child_process";
import { once } from "node:events";
import { randomUUID } from "node:crypto";
import { mkdirSync, writeFileSync } from "node:fs";
import { createServer, type IncomingMessage, type ServerResponse } from "node:http";
import { join, resolve } from "node:path";
import { createInterface } from "node:readline";
import { text } from "node:stream/consumers";
import type { Page } from "playwright";
import type { Fixture } from "./fixture.ts";

const module = resolve(import.meta.dirname, "../../../slop-voice");
const engine = "{scripted: {adapter: scripted, model: none";

// SlopVoice is Slop Voice's test build: a real server whose engines need no
// model. It hears what the test says it does.
interface Setup {
  detectors?: boolean;
  voices?: boolean;
  cloud?: CloudVoice;
  origins?: string[];
  limits?: string[];
  // What its summariser says, in turn, before it fails. Without it, there is
  // none.
  answers?: string[];
  // The profile that speaks, and more of them, as YAML.
  speaks?: string;
  speakers?: string;
  // More settings, a line each.
  settings?: string[];
}

export class SlopVoice {
  readonly #home: string;
  readonly #binary: string;
  readonly #origins: string[];
  readonly #host: string;
  readonly #config: string;
  readonly #env: Record<string, string>;
  #port = "0";
  #child: ChildProcess | undefined;
  #metrics = "";

  constructor(box: Fixture, origins: string[], host = "127.0.0.1") {
    this.#home = join(box.home, "slop-voice");
    this.#binary = join(this.#home, "slop-voice-test");
    this.#origins = origins;
    this.#host = host;
    this.#config = join(this.#home, "config.yaml");
    this.#env = { HOME: this.#home, XDG_RUNTIME_DIR: join(this.#home, "run") };
    mkdirSync(this.#home);
    execFileSync(box.go, ["build", "-o", this.#binary, "./cmd/slop-voice-test"], { cwd: module });
  }

  // start resolves with its address once it listens, the same one each time.
  // Hands-free needs detectors, to which Chromium's own beeps aren't speech.
  // Beside the scripted voice it can offer one that needs the user's consent.
  // Without voices it is up, and not ready.
  async start(heard: string[] = [], setup: Setup = {}) {
    this.configure(setup);
    const child = spawn(this.#binary, ["--config", this.#config, ...setup.limits ?? [], ...heard.flatMap(line => ["--heard", line]), ...(setup.answers ?? []).flatMap(line => ["--answers", line])], {
      env: this.#env, cwd: this.#home, stdio: ["ignore", "ignore", "pipe"],
    });
    this.#child = child;
    let log = "";
    const address = await new Promise<string>((accept, reject) => {
      const lines = createInterface({ input: child.stderr });
      lines.on("line", line => {
        log += line + "\n";
        this.#metrics = /msg="serving metrics" address=(\S+)/.exec(line)?.[1] ?? this.#metrics;
        const serving = /msg=serving address=(\S+)/.exec(line);
        if (serving) accept(serving[1]);
      });
      lines.once("close", () => reject(new Error(log)));
    });
    this.#port = new URL("http://" + address).port;
    return "http://" + address;
  }

  // configure writes the file, which a running one takes up on a reload.
  configure({ detectors = false, voices = true, cloud, origins = this.#origins, speaks = "scripted", speakers = "", settings = [], answers }: Setup = {}) {
    const selected = ["transcription", ...(voices ? ["synthesis"] : []), ...(detectors ? ["speech_detection", "turn_detection"] : []), ...(answers ? ["summary"] : [])];
    writeFileSync(this.#config, [
      `listen: ${this.#host}:${this.#port}`,
      "metrics: {listen: 127.0.0.1:0}", // a real service has the usual one
      `allowed_origins: ${JSON.stringify(origins)}`,
      `selected: {${selected.map(kind => `${kind}: ${kind === "synthesis" ? speaks : "scripted"}`).join(", ")}}`,
      `transcription: ${engine}}}`,
      `synthesis: ${engine}, voices: [low]}${cloud ? `, cloud: ${this.#cloudProfile(cloud)}` : ""}${speakers && ", " + speakers}}`,
      ...(cloud ? ["local_only: false", ...(speaks === "scripted" ? ["offered: {synthesis: [cloud]}"] : [])] : []),
      `speech_detection: ${engine}}}`,
      `turn_detection: ${engine}}}`,
      `summary: ${engine}}}`,
      ...settings,
    ].join("\n"));
  }

  // cli runs one of slop-voice's commands on the same configuration, models
  // and service.
  cli(...command: string[]) {
    return new Promise<{ failed: boolean; stdout: string; stderr: string }>(done => {
      execFile(this.#binary, ["--config", this.#config, ...command], { env: this.#env, cwd: this.#home },
        (error, stdout, stderr) => done({ failed: !!error, stdout, stderr }));
    });
  }

  // write puts a private file beside the configuration.
  write(name: string, content: string) {
    writeFileSync(join(this.#home, name), content, { mode: 0o600 });
  }

  // scrape is what monitoring reads.
  async scrape(): Promise<string> {
    const response = await fetch(`http://${this.#metrics}/metrics`);
    if (!response.ok) throw new Error(`the metrics answered ${response.status}`);
    return response.text();
  }

  #cloudProfile({ endpoint, key }: CloudVoice) {
    const file = join(this.#home, "key");
    writeFileSync(file, key, { mode: 0o600 });
    return `{adapter: openai-compatible, model: speech-1, endpoint: "${endpoint}/v1", credential_file: ${file}, sends_off_host: true, voices: [alloy, verse]}`;
  }

  async stop() {
    const child = this.#child;
    this.#child = undefined;
    if (!child || child.exitCode !== null) return;
    const closed = once(child, "close");
    child.kill();
    await closed;
  }
}

// CloudVoice stands in for a speech service on another machine. It is on this
// one, so its profile says that it passes on what it is sent.
export class CloudVoice {
  readonly key = "canary-" + randomUUID();
  // What it was sent, and with which key.
  readonly asked: { input: string; voice: string; authorization?: string }[] = [];
  endpoint = "";
  readonly #server = createServer((request, response) => void this.#answer(request, response));

  async start() {
    this.#server.listen(Number(this.endpoint.split(":").at(2) ?? 0), "127.0.0.1");
    await once(this.#server, "listening");
    const address = this.#server.address();
    if (typeof address === "object") this.endpoint = `http://127.0.0.1:${address!.port}`;
  }

  async #answer(request: IncomingMessage, response: ServerResponse) {
    if (request.url === "/v1/models") {
      response.writeHead(200, { "Content-Type": "application/json" }).end('{"data":[{"id":"speech-1"}]}');
      return;
    }
    const { input, voice }: { input: string; voice: string } = JSON.parse(await text(request));
    this.asked.push({ input, voice, authorization: request.headers.authorization });
    response.writeHead(200, { "Content-Type": "audio/pcm" }).end(Buffer.alloc(9600));
  }

  async stop() {
    if (!this.#server.listening) return;
    const closed = once(this.#server, "close");
    this.#server.close();
    this.#server.closeAllConnections();
    await closed;
  }
}

// Chromium hears its own beeps, and asks nobody.
export const microphone = ["--use-fake-device-for-media-stream", "--use-fake-ui-for-media-stream"];

// Counts the microphones that are on, from before the page runs.
export function countMicrophones(page: Page) {
  return page.addInitScript(() => {
    const tracks: MediaStreamTrack[] = [];
    Object.assign(window, { microphones: () => tracks.filter(t => t.readyState === "live").length, microphonesOpened: () => tracks.length });
    const media = navigator.mediaDevices as MediaDevices | undefined;
    if (!media) return;
    const open = media.getUserMedia.bind(media);
    media.getUserMedia = async constraints => {
      const stream = await open(constraints);
      tracks.push(...stream.getTracks());
      return stream;
    };
  });
}

// Has the page's microphone hear a tone while the test talks, and nothing
// otherwise. Call it before countMicrophones.
export function talkingMicrophone(page: Page) {
  return page.addInitScript(() => {
    const media = navigator.mediaDevices as MediaDevices | undefined;
    if (!media) return;
    let talking = false;
    const voices = new Set<GainNode>();
    window.talk = on => {
      talking = on;
      for (const { gain } of voices) gain.value = on ? 0.3 : 0;
    };
    media.getUserMedia = () => {
      const context = new AudioContext();
      const tone = context.createOscillator();
      const voice = context.createGain();
      const heard = context.createMediaStreamDestination();
      voice.gain.value = talking ? 0.3 : 0;
      tone.connect(voice).connect(heard);
      tone.start();
      voices.add(voice);
      return Promise.resolve(heard.stream);
    };
  });
}

// Lets the test hear what the page plays, and tell the tone that a request was
// sent from what is spoken, by its length.
export function listenIn(page: Page) {
  return page.addInitScript(() => {
    let tones = 0;
    let toneUntil = -Infinity;
    // oxlint-disable-next-line typescript/unbound-method -- applied to the node it is called on
    AudioBufferSourceNode.prototype.start = new Proxy(AudioBufferSourceNode.prototype.start, {
      apply(start, source, args: number[]) {
        if (source.buffer?.length === 2160) {
          tones++;
          // With what the analyser still has of it.
          toneUntil = args[0] + source.buffer.duration + 0.1;
        }
        return Reflect.apply(start, source, args);
      },
    });
    window.tones = () => tones;
    const taps = new Map<BaseAudioContext, AnalyserNode>();
    // oxlint-disable-next-line typescript/unbound-method -- applied to the node it is called on
    AudioNode.prototype.connect = new Proxy(AudioNode.prototype.connect, {
      apply(connect, node, args: unknown[]) {
        const [to] = args;
        if (to instanceof AudioDestinationNode) {
          let tap = taps.get(to.context);
          if (!tap) {
            tap = to.context.createAnalyser();
            tap.fftSize = 2048;
            taps.set(to.context, tap);
          }
          Reflect.apply(connect, node, [tap]);
        }
        return Reflect.apply(connect, node, args);
      },
    });
    window.loudness = () => Math.max(0, ...[...taps.values()].flatMap(tap => {
      if (tap.context.currentTime < toneUntil) return [];
      const samples = new Float32Array(tap.fftSize);
      tap.getFloatTimeDomainData(samples);
      return Array.from(samples, Math.abs);
    }));
  });
}

declare global {
  interface Window {
    talk: (on: boolean) => void;
    loudness: () => number;
    // How often the page sounded that a request was sent.
    tones: () => number;
    microphones: () => number;
    microphonesOpened: () => number;
  }
}
