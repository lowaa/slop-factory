import { execFile, execFileSync, spawn, type ChildProcess } from "node:child_process";
import { randomUUID } from "node:crypto";
import { once } from "node:events";
import { appendFileSync, chmodSync, existsSync, mkdirSync, readdirSync, readFileSync, rmSync, writeFileSync } from "node:fs";
import { createServer, request, type IncomingMessage, type ServerResponse } from "node:http";
import { homedir } from "node:os";
import { basename, join, resolve } from "node:path";
import { createInterface } from "node:readline";
import { text } from "node:stream/consumers";
import { eventually, fixture, type Fixture } from "../fixture.ts";
import { score } from "../../src/voice/setup_check/score.ts";
import { isOf, observed, samples, utterances } from "./scores.ts";

const here = import.meta.dirname;
const module = resolve(here, "../../../../slop-voice");
const PORTS = { front: 7861, daemon: 7862, voice: 7863, metrics: 7864 };
const local = `http://127.0.0.1:${PORTS.front}`;

interface Step {
  name: string;
  // Said first, for a reply to talk over.
  first?: string;
  say?: string[];
  command?: boolean;
}

interface Part {
  title: string;
  minutes: number;
  chat: string;
  steps: Step[];
}

// What the page did in a step of the sitting.
interface Sat {
  part: string;
  i: number;
  choice?: string;
  chat?: string;
  held: string[];
  questions: string[];
  sends: number;
  spoken?: number;
  audible?: number[];
  talkedOver?: boolean;
  missed?: number;
}

interface Result {
  clip: string;
  spoke: boolean;
}

export interface RigOptions {
  // A directory of WAV files to talk with.
  clips: string;
  // Where results go, a line each.
  results: string;
  // Console's and Slop Voice's HTTPS addresses, for a phone. lan is this
  // machine's address on the network, to open both at over plain HTTP too.
  phone?: { console: string; voice: string; lan?: string };
  // Slop Voice's data directory, with its engines and models.
  data?: string;
  device?: string;
  // Timed runs wait until this file is there.
  go?: string;
  // Runs Slop Voice in a network namespace with nothing but loopback.
  alone?: boolean;
}

const quoted = (words: (string | number)[]) => words.map(w => `'${w}'`).join(" ");

// RealVoice is Slop Voice as it is installed, with real engines, in a home and
// on ports of its own.
export class RealVoice {
  readonly home: string;
  readonly log: string[] = [];
  readonly #options: RigOptions;
  readonly #binary: string;
  #child: ChildProcess | undefined;
  #relay: ChildProcess | undefined;

  constructor(box: Fixture, options: RigOptions) {
    this.#options = options;
    this.home = join(box.home, "slop-voice");
    this.#binary = join(this.home, "slop-voice");
    mkdirSync(this.home);
    execFileSync(box.go, ["build", "-o", this.#binary, "./cmd/slop-voice"], { cwd: module });
    this.configure();
  }

  get env() {
    return { PATH: process.env.PATH!, HOME: this.home, XDG_RUNTIME_DIR: join(this.home, "run"),
      XDG_DATA_HOME: this.#options.data ?? join(homedir(), ".local/share") };
  }

  get config() {
    return join(this.home, "config.yaml");
  }

  // configure writes the file. transcriber is the profile that is selected.
  configure({ transcriber = "first", second = "", logLevel = "info" }: { transcriber?: string; second?: string; logLevel?: string } = {}) {
    const { phone, device = "gpu" } = this.#options;
    const lan = phone?.lan;
    writeFileSync(this.config, [
      `listen: ${lan ? "0.0.0.0" : "127.0.0.1"}:${PORTS.voice}`,
      `metrics: {listen: 127.0.0.1:${PORTS.metrics}}`,
      `allowed_origins: ${JSON.stringify([local, ...(phone ? [phone.console] : []), ...(lan ? [`http://${lan}:${PORTS.daemon}`] : [])])}`,
      `log_level: ${logLevel}`,
      "vocabulary: [slop-bot, Slop Voice, Console, drover, Tailscale, pull request]",
      `selected: {transcription: ${transcriber}, synthesis: kokoro, speech_detection: silero, turn_detection: smart-turn, summary: qwen}`,
      `transcription: {first: {adapter: whisper.cpp, model: ${device === "gpu" ? "whisper-large-v3-turbo" : "whisper-small-en"}, device: ${device}}${second && `, second: ${second}`}}`,
      "synthesis: {kokoro: {adapter: kokoro, model: kokoro, voices: [bf_emma, bf_isabella]}}",
      "speech_detection: {silero: {adapter: silero, model: silero-vad}}",
      "turn_detection: {smart-turn: {adapter: smart-turn, model: smart-turn}}",
      `summary: {qwen: {adapter: pi, model: "qwen3:4b-instruct", endpoint: "http://127.0.0.1:11435/v1", timeout: 20s}}`,
    ].join("\n"));
  }

  // Ports are passed in and out of the namespace by sockets.
  #command(): string[] {
    const serve = [this.#binary, "--config", this.config, "serve"];
    if (!this.#options.alone) return serve;
    const node = [process.execPath, "--experimental-strip-types", "--no-warnings", join(here, "relay.ts")];
    const socket = (name: string | number) => join(this.home, `${name}.sock`);
    this.#relay ??= spawn(node[0], [...node.slice(1), String(PORTS.voice), socket(PORTS.voice), String(PORTS.metrics), socket(PORTS.metrics), socket("model"), "11435"], { stdio: "inherit" });
    const inside = [...node, socket(PORTS.voice), PORTS.voice, socket(PORTS.metrics), PORTS.metrics, "11435", socket("model")];
    return ["unshare", "-rn", "--kill-child", "sh", "-c", `ip link set lo up && { ${quoted(inside)} >/dev/null 2>&1 & exec ${quoted(serve)}; }`];
  }

  // How often anything in the namespace tried to reach another machine.
  escapes() {
    const [names, values] = readFileSync(`/proc/${this.pid}/net/snmp`, "utf8").split("\n").filter(l => l.startsWith("Ip: ")).map(l => l.split(" "));
    return Number(values[names.indexOf("OutNoRoutes")]);
  }

  async start() {
    const [command, ...args] = this.#command();
    const child = spawn(command, args, { env: this.env, cwd: this.home, stdio: ["ignore", "ignore", "pipe"] });
    this.#child = child;
    await new Promise<void>((accept, reject) => {
      const lines = createInterface({ input: child.stderr });
      lines.on("line", line => {
        this.log.push(line);
        if (line.includes("msg=serving address")) accept();
      });
      lines.once("close", () => reject(new Error(this.log.slice(-20).join("\n"))));
    });
    // The relays may be a moment behind it.
    await eventually(() => this.scrape().then(() => true, () => false), true);
  }

  // Slop Voice's own process: unshare's child, when it runs alone.
  get pid() {
    const { pid } = this.#child!;
    if (!this.#options.alone) return pid!;
    return Number(readFileSync(`/proc/${pid}/task/${pid}/children`, "utf8").trim().split(" ")[0]);
  }

  // cli runs a command without holding up the front, as a download takes long.
  cli(...args: string[]) {
    return new Promise<{ failed: boolean; said: string }>(done => {
      execFile(this.#binary, ["--config", this.config, ...args], { env: this.env },
        (error, stdout, stderr) => done({ failed: !!error, said: stdout + stderr }));
    });
  }

  async scrape() {
    return (await fetch(`http://127.0.0.1:${PORTS.metrics}/metrics`)).text();
  }

  async stop() {
    const child = this.#child;
    if (!child || child.exitCode !== null) return;
    const closed = once(child, "close");
    process.kill(this.pid);
    this.#child = undefined;
    await closed;
  }

  release() {
    this.#relay?.kill();
  }
}

// Rig is Console with a scripted agent, real Slop Voice, and a front that adds
// the acceptance driver to the Voice page. It is one address to a browser here
// and, through Tailscale Serve, another to a phone.
export class Rig {
  readonly box: Fixture;
  readonly voice: RealVoice;
  readonly address = local;
  // Resolves when a run says that it is over.
  readonly finished: Promise<void>;
  #finish = () => {};
  readonly #options: RigOptions;
  readonly #sentences: Record<string, string[][]> = JSON.parse(readFileSync(join(here, "sentences.json"), "utf8"));
  readonly #sitting: Record<string, Part> = JSON.parse(readFileSync(join(here, "sitting.json"), "utf8"));
  // The sitting's chats, by the name its parts have for them.
  readonly #chats: Record<string, string> = {};
  readonly #begun = { prompts: new Map<string, number>(), log: 0, at: 0 };
  readonly #front = createServer((req, res) => void this.#answer(req, res).catch(() => res.destroy()));
  readonly #daemon = `http://127.0.0.1:${PORTS.daemon}`;
  #stopDaemon = async () => {};
  #before = new Map<string, number>();
  #promptsBefore = 0;
  chat = "";
  // Its replies are short, so that what was heard stays in sight.
  #reading = "";
  onResult?: (result: Result) => void;

  constructor(options: RigOptions) {
    this.#options = options;
    this.finished = new Promise(done => { this.#finish = done; });
    const { phone } = options;
    const lan = phone?.lan;
    // The front gives the daemon its own address for the local one.
    const voice = { [`http://127.0.0.1:${PORTS.daemon}`]: `http://127.0.0.1:${PORTS.voice}`, ...(phone && { [phone.console]: phone.voice }),
      ...(lan && { [`http://${lan}:${PORTS.daemon}`]: `http://${lan}:${PORTS.voice}` }) };
    this.box = fixture({ voice });
    this.box.build();
    const pi = join(this.box.home, "bin/pi");
    rmSync(pi);
    writeFileSync(pi, `#!/bin/sh\nexec "${process.execPath}" --experimental-strip-types --no-warnings "${join(here, "agent.ts")}" "$@"\n`);
    chmodSync(pi, 0o755);
    this.voice = new RealVoice(this.box, options);
  }

  async start() {
    await this.startDaemon();
    await this.voice.start();
    this.#front.on("upgrade", (_, socket) => socket.destroy()); // Console's terminal, which no run opens
    this.#front.listen(PORTS.front, "127.0.0.1");
    await once(this.#front, "listening");
    this.chat = await this.create("Acceptance");
    this.#reading = await this.create("Reading aloud", "acceptance/brief");
    await this.#prepareSitting();
    this.#before = samples(await this.voice.scrape());
  }

  /* oxlint-disable no-await-in-loop -- one after another, so that the order is known */
  async #prepareSitting() {
    this.#chats.job = await this.create("Long job", "acceptance/thinking");
    this.#chats.listen = await this.create("Listening");
    this.#chats.thinking = await this.create("Talking", "acceptance/thinking");
    this.#chats.long = await this.create("Commands", "acceptance/long");
    // Something to read aloud.
    for (const [i, prompt] of ["One", "Two", "Three", "Four"].entries()) {
      await this.call("SendPrompt", { id: this.#chats.listen, requestId: randomUUID(), text: prompt, action: "PROMPT_ACTION_SEND" });
      await eventually(async () => (await this.messages(this.#chats.listen)).filter(m => m.role === "assistant").length, i + 1);
      // It takes no other until the turn is over, which is a moment later.
      await eventually(async () => !(await this.call("GetChat", { id: this.#chats.listen })).chat.live, true);
    }
  }

  async #beginStep() {
    for (const chat of Object.values(this.#chats)) this.#begun.prompts.set(chat, (await this.prompts(chat)).length);
    Object.assign(this.#begun, { log: this.voice.log.length, at: Date.now() });
  }
  /* oxlint-enable no-await-in-loop */

  // What went to an agent since the step began, whichever chat it went to.
  async #sent() {
    const each = await Promise.all([...this.#begun.prompts].map(async ([chat, before]) => (await this.prompts(chat)).slice(before)));
    return each.flat();
  }

  async #sit(what: string, url: URL, body: string): Promise<object> {
    switch (what) {
      case "part": return this.#sitting[url.searchParams.get("name")!];
      case "begin": await this.#beginStep(); break;
      case "heard": return { sent: await this.#sent() };
      case "end": await this.#endStep(JSON.parse(body)); break;
      case "microphone": this.record({ kind: "microphone", ...JSON.parse(body) }); break;
      default: throw new Error(`no such part of the sitting: ${what}`);
    }
    return {};
  }

  // As with what is read aloud, only counts are kept.
  async #endStep({ part, i, held, questions, ...rest }: Sat) {
    const { name, first, say, command } = this.#sitting[part].steps[i];
    const sent = (await this.#sent()).filter(words => !first || !isOf([first], words));
    const own = (all: string[]) => say ? all.filter(words => isOf(say, words)) : [];
    const count = (all: string[]) => ({ own: own(all).length, other: all.length - own(all).length });
    this.record({
      kind: "step", at: new Date(this.#begun.at).toISOString(), part, i, name, seconds: Math.round((Date.now() - this.#begun.at) / 1000), ...rest,
      questions: questions.length, sent: count(sent), held: count(held),
      ...(say && !command && score(say, own(sent).join(" "), true)),
      utterances: utterances(this.voice.log.slice(this.#begun.log)),
    });
  }

  async startDaemon() {
    const { console: address = "", lan } = this.#options.phone ?? {};
    const daemon = await this.box.start(!!lan, String(PORTS.daemon), address, !!lan);
    this.#stopDaemon = daemon.stop;
  }

  stopDaemon() {
    return this.#stopDaemon();
  }

  async close() {
    this.#front.close();
    this.#front.closeAllConnections();
    await this.voice.stop();
    this.voice.release();
    await this.#stopDaemon();
    this.box.clean();
  }

  page(run = "", chat = this.chat) {
    return `/manage/?view=voice&chat=${chat}${run && `&run=${run}`}`;
  }

  async call(method: string, body: object) {
    const response = await fetch(`${this.#daemon}/api/slopbot.web.v1.ChatService/${method}`, {
      method: "POST", body: JSON.stringify(body),
      headers: { "Connect-Protocol-Version": "1", "Content-Type": "application/json", Origin: this.#daemon },
    });
    if (!response.ok) throw new Error(`${method}: ${response.status}`);
    return response.json();
  }

  async create(title: string, model = "acceptance/replies"): Promise<string> {
    const { chat } = await this.call("CreateChat", { requestId: randomUUID(), title, scope: { kind: "global" }, settings: { model } });
    return chat.id;
  }

  async messages(chat = this.chat): Promise<{ role: string; body: string }[]> {
    const all: { role: string; body: string }[] = [];
    let before: string | undefined;
    do {
      const { messages = [], older } = await this.call("GetChat", { id: chat, pageSize: 100, before }); // oxlint-disable-line no-await-in-loop -- each page names the next
      all.unshift(...messages);
      before = older;
    } while (before && before !== "0");
    return all;
  }

  async prompts(chat = this.chat) {
    return (await this.messages(chat)).filter(m => m.role === "user").map(m => m.body);
  }

  record(result: object) {
    appendFileSync(this.#options.results, JSON.stringify(result) + "\n");
  }

  async #answer(req: IncomingMessage, res: ServerResponse) {
    const url = new URL(req.url!, local);
    if (url.pathname.startsWith("/acceptance/")) return this.#own(req, res, url);
    return this.#pass(req, res, url.pathname);
  }

  async #own(req: IncomingMessage, res: ServerResponse, url: URL) {
    const json = (body: object) => { res.writeHead(200, { "Content-Type": "application/json" }).end(JSON.stringify(body)); };
    const path = url.pathname.slice("/acceptance/".length);
    if (path === "driver.js" || path === "sitting.js") {
      res.writeHead(200, { "Content-Type": "text/javascript", "Cache-Control": "no-store" }).end(readFileSync(join(here, path)));
    } else if (path === "") {
      res.writeHead(200, { "Content-Type": "text/html; charset=utf-8" }).end(this.#guide());
    } else if (path === "go") {
      json({ go: !this.#options.go || existsSync(this.#options.go) });
    } else if (path === "clips") {
      json(this.#clips(url));
    } else if (path.startsWith("clips/")) {
      this.#clip(path, res);
    } else if (path === "read") {
      json({ sentences: this.#sentences[url.searchParams.get("set")!].slice(0, Number(url.searchParams.get("count"))).map(ways => ways[0]) });
    } else if (path === "result") {
      json(await this.#result(JSON.parse(await text(req))));
    } else if (path === "read/begin") {
      this.#promptsBefore = (await this.prompts(this.#reading)).length;
      this.#before = samples(await this.voice.scrape());
      json({});
    } else if (path === "read/heard") {
      json({ words: (await this.#heard()).join(" ") });
    } else if (path === "read/end") {
      json(await this.#read(JSON.parse(await text(req))));
    } else if (path.startsWith("sitting/")) {
      json(await this.#sit(path.slice("sitting/".length), url, await text(req)));
    } else if (path === "done") {
      json({});
      this.#finish();
    } else {
      res.writeHead(404).end();
    }
  }

  #clips(url: URL) {
    const [from, count] = [Number(url.searchParams.get("from")), Number(url.searchParams.get("count"))];
    const all = readdirSync(this.#options.clips).filter(f => f.startsWith("australian") && f.endsWith(".wav")).toSorted();
    return { clips: Array.from({ length: count }, (_, i) => all[(from + i) % all.length]) };
  }

  #clip(path: string, res: ServerResponse) {
    const file = join(this.#options.clips, basename(path));
    if (existsSync(file)) res.writeHead(200, { "Content-Type": "audio/wav" }).end(readFileSync(file));
    else res.writeHead(404).end();
  }

  // A result with what the server measured of the same turn.
  async #result(result: Result) {
    this.onResult?.(result);
    const after = samples(await this.voice.scrape());
    this.record({ kind: "turn", at: new Date().toISOString(), ...result, server: observed(this.#before, after) });
    this.#before = after;
    return {};
  }

  async #heard() {
    return (await this.prompts(this.#reading)).slice(this.#promptsBefore);
  }

  // Only the counts are kept, not what was read or heard.
  async #read({ set, i }: { set: string; i: number }) {
    const heard = await this.#heard();
    const after = samples(await this.voice.scrape());
    const server = observed(this.#before, after);
    this.#before = after;
    this.record({ kind: "read", set, i, turns: heard.length, ...score(this.#sentences[set][i], heard.join(" ")), server });
    return {};
  }

  #guide() {
    const link = (run: string, name: string, chat = this.chat) => `<p><a href="${this.page(run, chat)}">${name}</a></p>`;
    return `<!doctype html><meta name="viewport" content="width=device-width"><title>Slop Voice acceptance</title>
<body style="font:18px sans-serif;margin:16px;line-height:1.6"><h1>Slop Voice acceptance</h1>
<h2>Short sitting</h2>${Object.entries(this.#sitting).map(([name, { title, minutes, chat }]) => link(`sit:${name}`, `${title} (${minutes} min)`, this.#chats[chat])).join("")}
<h2>Leave it running</h2>${link("latency:60:0", "60 turns, first half")}${link("latency:60:60", "60 turns, second half")}
<h2>Read aloud</h2>${link("read:quiet:20", "20 sentences in a quiet room", this.#reading)}${link("read:noisy:10", "10 sentences in noise", this.#reading)}
<h2>Talk freely</h2>${link("off", "The Voice page as it is")}</body>`;
  }

  async #pass(req: IncomingMessage, res: ServerResponse, path: string) {
    const headers = { ...req.headers };
    if (headers.host === new URL(local).host) {
      headers.host = new URL(this.#daemon).host;
      if (headers.origin === local) headers.origin = this.#daemon;
    }
    const page = path === "/manage/";
    if (page) delete headers["accept-encoding"];
    const upstream = request(this.#daemon, { method: req.method, path: req.url, headers });
    upstream.on("error", () => res.destroy());
    res.on("close", () => upstream.destroy());
    req.pipe(upstream);
    const response = await new Promise<IncomingMessage>(accept => { upstream.once("response", accept); });
    if (!page) {
      res.writeHead(response.statusCode!, response.headers);
      response.pipe(res);
      return;
    }
    const html = (await text(response)).replace("<head>", '<head><script src="/acceptance/driver.js"></script><script src="/acceptance/sitting.js"></script>');
    delete response.headers["content-length"];
    res.writeHead(response.statusCode!, response.headers).end(html);
  }
}

// Seconds since the log of a run began to matter, by what a line says.
export function talkedOver(log: string[]) {
  return log.flatMap(line => {
    const took = /silent_after=([\d.]+)(ms|s)/.exec(line);
    return took ? [Number(took[1]) * (took[2] === "s" ? 1000 : 1)] : [];
  });
}
