import { execFileSync, spawn } from "node:child_process";
import { once } from "node:events";
import { mkdirSync, mkdtempSync, readdirSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join, resolve } from "node:path";
import { createInterface } from "node:readline";
import type { TestContext } from "node:test";
import { chromium, type Page } from "playwright";
import { host } from "@slop-factory/voice/e2e_gateway";
import { Gateway } from "./gateway.ts";

const project = resolve(import.meta.dirname, "..");
const page = resolve(import.meta.dirname, "dist");
export const origin = "https://" + host;
// What a home network's address looks like to a browser: not a secure one.
export const plain = "console.example.test";

type Options = {
  origins?: string[];
  secret?: string;
  flags?: string[];
  // Where monitoring finds the server, if it needs to know beforehand.
  metrics?: string;
  // What the microphone hears, over and over: seconds of sound and of silence
  // by turns. Chromium's own beeps otherwise.
  microphone?: number[];
  // It can't speak until it is started again.
  broken?: boolean;
};

// Server is the built slop-voice-test, in a home of its own.
class Server {
  log = "";
  address = "";
  readonly home = mkdtempSync(join(tmpdir(), "sv-"));
  #child: ReturnType<typeof spawn> | undefined;
  readonly #options: Options;

  constructor(options: Options) {
    this.#options = options;
    mkdirSync(join(this.home, "work"));
    execFileSync("go", ["build", "-o", join(this.home, "slop-voice-test"), "./cmd/slop-voice-test"], { cwd: project });
  }

  // start resolves once it listens. A broken one can't speak.
  async start(port: number, { broken = false } = {}) {
    const { origins = [origin], secret, flags = [], metrics = "127.0.0.1:0" } = this.#options;
    const config = join(this.home, "config.yaml");
    if (secret) writeFileSync(join(this.home, "secret"), secret, { mode: 0o600 });
    writeFileSync(config, [
      `listen: 127.0.0.1:${port}`,
      `metrics: {listen: "${metrics}"}`, // a real service has the usual one
      `allowed_origins: ${JSON.stringify(origins)}`,
      secret ? "secret_file: secret" : "",
      "selected: {transcription: scripted, synthesis: scripted, speech_detection: scripted, turn_detection: scripted}",
      "speech_detection: {scripted: {adapter: scripted, model: none}}",
      "turn_detection: {scripted: {adapter: scripted, model: none}}",
      "transcription: {scripted: {adapter: scripted, model: none}}",
      broken ? "synthesis: {scripted: {adapter: openai-compatible, model: none, endpoint: 'http://127.0.0.1:1/v1', voices: [low]}}"
        : "synthesis: {scripted: {adapter: scripted, model: none, voices: [low, high]}}",
    ].join("\n"));
    const work = join(this.home, "work");
    this.#child = spawn(join(this.home, "slop-voice-test"), ["--config", config, "--page", page, ...flags], {
      env: { HOME: work, TMPDIR: work, XDG_RUNTIME_DIR: join(this.home, "run") }, cwd: work, stdio: ["ignore", "ignore", "pipe"],
    });
    const lines = createInterface({ input: this.#child.stderr! });
    await new Promise<void>((accept, reject) => {
      lines.on("line", line => {
        this.log += line + "\n";
        const serving = /msg=serving address=(\S+)/.exec(line);
        if (!serving) return;
        this.address = serving[1];
        accept();
      });
      lines.once("close", () => reject(new Error(this.log)));
    });
  }

  async stop() {
    if (!this.#child || this.#child.exitCode !== null) return;
    const closed = once(this.#child, "close");
    this.#child.kill();
    await closed;
  }

  // Starts it again where the page and monitoring already look for it.
  async restart(options: { broken?: boolean } = {}) {
    await this.stop();
    await this.start(Number(new URL("http://" + this.address).port), options);
  }

  written() {
    return readdirSync(join(this.home, "work"), { recursive: true });
  }
}

function recording(dir: string, seconds: number[]) {
  const rate = 16_000;
  const pcm = Buffer.concat(seconds.map((s, i) => {
    const part = Buffer.alloc(Math.round(s * rate) * 2);
    if (i % 2 === 0) for (let at = 0; at < part.length / 2; at++) part.writeInt16LE(Math.round(8000 * Math.sin(at * 440 * 2 * Math.PI / rate)), at * 2);
    return part;
  }));
  const header = Buffer.alloc(44);
  header.write("RIFF");
  header.writeUInt32LE(36 + pcm.length, 4);
  header.write("WAVEfmt ", 8);
  header.writeUInt32LE(16, 16);
  header.writeUInt16LE(1, 20);
  header.writeUInt16LE(1, 22);
  header.writeUInt32LE(rate, 24);
  header.writeUInt32LE(rate * 2, 28);
  header.writeUInt16LE(2, 32);
  header.writeUInt16LE(16, 34);
  header.write("data", 36);
  header.writeUInt32LE(pcm.length, 40);
  const path = join(dir, "microphone.wav");
  writeFileSync(path, Buffer.concat([header, pcm]));
  return path;
}

// Desk is Slop Voice behind its gateway, and a browser to use it from. The
// browser can reach the two of them and nothing else.
export class Desk {
  readonly server: Server;
  readonly gateway: Gateway;
  readonly asked = new Set<string>();
  readonly page: Page;

  private constructor(server: Server, gateway: Gateway, tab: Page) {
    this.server = server;
    this.gateway = gateway;
    this.page = tab;
    tab.on("request", r => this.asked.add(new URL(r.url()).host));
    tab.on("websocket", s => this.asked.add(new URL(s.url()).host));
  }

  static async open(t: TestContext, options: Options = {}) {
    const server = new Server(options);
    t.after(async () => {
      await server.stop();
      rmSync(server.home, { recursive: true, force: true });
    });
    await server.start(0, options);
    const gateway = new Gateway(server.home, () => "http://" + server.address);
    t.after(() => gateway.close());
    const port = await gateway.listen();
    const browser = await chromium.launch({
      args: [
        `--host-resolver-rules=MAP ${host}:443 127.0.0.1:${port}, MAP ${plain}:80 ${server.address}, MAP * ~NOTFOUND`,
        "--ignore-certificate-errors-spki-list=" + gateway.pin,
        "--use-fake-device-for-media-stream", "--use-fake-ui-for-media-stream",
        ...(options.microphone ? ["--use-file-for-fake-audio-capture=" + recording(server.home, options.microphone)] : []),
      ],
    });
    t.after(() => browser.close());
    const context = await browser.newContext();
    await context.addCookies([gateway.cookie]);
    const tab = await context.newPage();
    tab.setDefaultTimeout(30_000);
    return new Desk(server, gateway, tab);
  }

  button(name: string) {
    return this.page.getByRole("button", { name, exact: true });
  }

  event(text: string | RegExp) {
    return this.page.getByRole("listitem").filter({ hasText: text });
  }

  // status waits for the page to say it.
  async status(text: string | RegExp) {
    const status = this.page.getByRole("status");
    try {
      await status.filter({ hasText: text }).waitFor();
    } catch (cause) {
      throw new Error(`the page says "${await status.textContent()}", not "${text}"`, { cause });
    }
  }

  async connect(at = origin, mode = "While I talk") {
    await this.page.goto(at);
    await this.page.getByLabel("Microphone").selectOption(mode);
    await this.button("Connect").click();
  }

  // talk says something for the nth time, for as long as it takes to be heard.
  async talk(nth: number) {
    await this.button("Talk").click();
    // Less than a tenth of a second isn't speech.
    await this.event("A second of sound").nth(nth - 1).waitFor();
    await this.button("Done talking").click();
  }

  async say(words: string) {
    await this.page.getByLabel("Text to speak").fill(words);
    await this.button("Speak").click();
  }
}
