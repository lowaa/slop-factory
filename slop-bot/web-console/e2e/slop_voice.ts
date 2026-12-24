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
  async start(heard: string[] = []) {
    const config = join(this.#home, "config.yaml");
    writeFileSync(config, [
      `listen: ${this.#host}:${this.#port}`,
      `allowed_origins: ${JSON.stringify(this.#origins)}`,
      "selected: {transcription: scripted, synthesis: scripted}",
      `transcription: ${engine}}}`,
      `synthesis: ${engine}, voices: [low]}}`,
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

declare global {
  interface Window {
    microphones: () => number;
    microphonesOpened: () => number;
  }
}
