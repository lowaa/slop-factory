import { execFileSync, spawn, type ChildProcess } from "node:child_process";
import { once } from "node:events";
import { mkdirSync, writeFileSync } from "node:fs";
import { join, resolve } from "node:path";
import { createInterface } from "node:readline";
import type { Page } from "playwright";
import type { Fixture } from "./fixture.ts";

const module = resolve(import.meta.dirname, "../../../slop-voice");
const engine = "{scripted: {adapter: scripted, model: none";

// SlopVoice is Slop Voice's test build: a real server whose engines need no
// model. It hears what the test says it does.
export class SlopVoice {
  readonly #home: string;
  readonly #binary: string;
  readonly #origins: string[];
  readonly #host: string;
  #port = "0";
  #child: ChildProcess | undefined;

  constructor(box: Fixture, origins: string[], host = "127.0.0.1") {
    this.#home = join(box.home, "slop-voice");
    this.#binary = join(this.#home, "slop-voice-test");
    this.#origins = origins;
    this.#host = host;
    mkdirSync(this.#home);
    execFileSync(box.go, ["build", "-o", this.#binary, "./cmd/slop-voice-test"], { cwd: module });
  }

  // start resolves with its address once it listens, the same one each time.
  // Hands-free needs detectors, to which Chromium's own beeps aren't speech.
  async start(heard: string[] = [], { detectors = false } = {}) {
    const selected = ["transcription", "synthesis", ...(detectors ? ["speech_detection", "turn_detection"] : [])];
    const config = join(this.#home, "config.yaml");
    writeFileSync(config, [
      `listen: ${this.#host}:${this.#port}`,
      `allowed_origins: ${JSON.stringify(this.#origins)}`,
      `selected: {${selected.map(kind => kind + ": scripted").join(", ")}}`,
      `transcription: ${engine}}}`,
      `synthesis: ${engine}, voices: [low]}}`,
      `speech_detection: ${engine}}}`,
      `turn_detection: ${engine}}}`,
    ].join("\n"));
    const child = spawn(this.#binary, ["--config", config, ...heard.flatMap(line => ["--heard", line])], {
      env: { HOME: this.#home, XDG_RUNTIME_DIR: join(this.#home, "run") }, cwd: this.#home, stdio: ["ignore", "ignore", "pipe"],
    });
    this.#child = child;
    let log = "";
    const address = await new Promise<string>((accept, reject) => {
      const lines = createInterface({ input: child.stderr });
      lines.on("line", line => {
        log += line + "\n";
        const serving = /msg=serving address=(\S+)/.exec(line);
        if (serving) accept(serving[1]);
      });
      lines.once("close", () => reject(new Error(log)));
    });
    this.#port = new URL("http://" + address).port;
    return "http://" + address;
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

// Lets the test hear what the page plays.
export function listenIn(page: Page) {
  return page.addInitScript(() => {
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
    microphones: () => number;
    microphonesOpened: () => number;
  }
}
