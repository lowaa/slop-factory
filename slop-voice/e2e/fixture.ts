import { execFileSync, spawn } from "node:child_process";
import { once } from "node:events";
import { mkdirSync, mkdtempSync, readdirSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join, resolve } from "node:path";
import { createInterface } from "node:readline";
import type { TestContext } from "node:test";
import { chromium, type Page } from "playwright";
import { Gateway, host } from "./gateway.ts";

const project = resolve(import.meta.dirname, "..");
const page = resolve(import.meta.dirname, "dist");
export const origin = "https://" + host;
// What a home network's address looks like to a browser: not a secure one.
export const plain = "console.example.test";

type Options = {
  origins?: string[];
  secret?: string;
  flags?: string[];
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

  // start resolves once it listens.
  async start(port: number) {
    const { origins = [origin], secret, flags = [] } = this.#options;
    const config = join(this.home, "config.yaml");
    if (secret) writeFileSync(join(this.home, "secret"), secret, { mode: 0o600 });
    writeFileSync(config, [
      `listen: 127.0.0.1:${port}`,
      `allowed_origins: ${JSON.stringify(origins)}`,
      secret ? "secret_file: secret" : "",
      "selected: {transcription: scripted, synthesis: scripted}",
      "transcription: {scripted: {adapter: scripted, model: none}}",
      "synthesis: {scripted: {adapter: scripted, model: none, voices: [low, high]}}",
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

  written() {
    return readdirSync(join(this.home, "work"), { recursive: true });
  }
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
    await server.start(0);
    const gateway = new Gateway(server.home, () => "http://" + server.address);
    t.after(() => gateway.close());
    const port = await gateway.listen();
    const browser = await chromium.launch({
      args: [
        `--host-resolver-rules=MAP ${host}:443 127.0.0.1:${port}, MAP ${plain}:80 ${server.address}, MAP * ~NOTFOUND`,
        "--ignore-certificate-errors-spki-list=" + gateway.pin,
        "--use-fake-device-for-media-stream", "--use-fake-ui-for-media-stream",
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
    await this.page.getByRole("status").filter({ hasText: text }).waitFor();
  }

  async connect(at = origin) {
    await this.page.goto(at);
    await this.button("Connect").click();
  }

  // talk says something for the nth time, for as long as it takes to be heard.
  async talk(nth: number) {
    await this.button("Talk").click();
    await this.event("Listening").nth(nth - 1).waitFor();
    await this.button("Done talking").click();
  }

  async say(words: string) {
    await this.page.getByLabel("Text to speak").fill(words);
    await this.button("Speak").click();
  }
}
