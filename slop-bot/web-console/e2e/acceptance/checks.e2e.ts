import assert from "node:assert/strict";
import { execFileSync, spawnSync } from "node:child_process";
import { mkdirSync, readdirSync, readFileSync, rmSync, statSync, writeFileSync } from "node:fs";
import { homedir } from "node:os";
import { join } from "node:path";
import { test, type TestContext } from "node:test";
import { chromium, type Page } from "playwright";
import { eventually } from "../fixture.ts";
import { Rig, type RigOptions } from "./rig.ts";
import { utterances as writtenDown } from "./scores.ts";

// The checks that need Slop Voice's real engines, on a machine that has them:
//
//   CLIPS=<accuracy/fetch.py's directory> node --experimental-strip-types --test e2e/acceptance/checks.e2e.ts
const clips = process.env.CLIPS!;
const words: { file: string; text?: string }[] = JSON.parse(readFileSync(join(import.meta.dirname, "../../../../slop-voice/accuracy/clips.json"), "utf8"));
// Plain sentences, which nothing is asked about, and one that lasts.
const [plain, other, third, long] = ["australian-1546.wav", "australian-1590.wav", "australian-1157.wav", "australian-145.wav"];

interface Hand {
  loud: () => boolean;
  prompts: number[];
  talk: (clip: string) => Promise<void>;
  tones: () => number;
  hearItself: () => void;
  // Of what it heard of itself.
  loudest: () => number;
}

declare global {
  interface Window {
    acceptance: Hand;
    // How often the microphone was asked for.
    opened: () => number;
  }
}

class Phone {
  readonly page: Page;
  readonly rig: Rig;
  cancelled = 0;

  private constructor(page: Page, rig: Rig) {
    this.page = page;
    this.rig = rig;
    page.on("request", request => { if (request.url().endsWith("/StopTurn")) this.cancelled++; });
  }

  // microphone is a recording for the browser's own microphone to hear.
  static async open(t: TestContext, rig: Rig, microphone = "") {
    const browser = await chromium.launch({ args: microphone ? ["--use-fake-ui-for-media-stream", "--use-fake-device-for-media-stream", `--use-file-for-fake-audio-capture=${microphone}%noloop`] : [] });
    t.after(() => browser.close());
    const context = await browser.newContext({ viewport: { width: 360, height: 720 }, isMobile: true, hasTouch: true });
    context.setDefaultTimeout(45_000);
    const page = await context.newPage();
    await page.addInitScript(() => {
      const media = navigator.mediaDevices;
      let opened = 0;
      Object.assign(window, { opened: () => opened });
      // The driver replaces this, so count at its setter.
      let ask = media.getUserMedia.bind(media);
      Object.defineProperty(media, "getUserMedia", { configurable: true, get: () => ask, set: next => {
        ask = (...args) => { opened++; return next(...args); };
      } });
    });
    return new Phone(page, rig);
  }

  open(chat?: string, run = "hand") {
    return this.page.goto(this.rig.address + this.rig.page(run, chat));
  }

  opened() {
    return this.page.evaluate(() => window.opened());
  }

  button(name: string | RegExp) {
    return this.page.getByRole("button", { name });
  }

  status(text: string | RegExp) {
    return this.page.getByRole("status").filter({ hasText: text }).waitFor();
  }

  async handsFree() {
    await this.button("Start hands-free").tap();
    await this.status(/^Listening$/);
  }

  talk(clip: string) {
    return this.page.evaluate(name => window.acceptance.talk(name), clip);
  }

  loud(yes: boolean) {
    return this.page.waitForFunction(want => window.acceptance.loud() === want, yes);
  }

  async quiet() {
    const stop = this.button("Stop speaking");
    if (await stop.count()) await stop.tap().catch(() => {});
    await this.loud(false);
  }
}

async function rigFor(t: TestContext, options: Partial<RigOptions> = {}) {
  const rig = new Rig({ clips, results: "/dev/null", ...options });
  t.after(() => rig.close());
  return rig;
}

const files = (dir: string): string[] => readdirSync(dir, { recursive: true, withFileTypes: true })
  .filter(e => e.isFile()).map(e => join(e.parentPath, e.name));

// Runs of four words, so that a line which quotes any part is found.
function quotes(text: string) {
  const all = text.toLowerCase().match(/[a-z']+/g) ?? [];
  return all.slice(3).map((_, i) => all.slice(i, i + 4).join(" "));
}

function finds(secrets: string[], text: string) {
  const plainText = (text.toLowerCase().match(/[a-z']+/g) ?? []).join(" ");
  return secrets.flatMap(quotes).filter(q => plainText.includes(q));
}

async function keepsPrivate(t: TestContext) {
  const rig = await rigFor(t, { alone: true });
  rig.voice.configure({ logLevel: "debug" });
  const started = Date.now();
  await rig.start();
  const phone = await Phone.open(t, rig);
  await phone.open();
  await phone.handsFree();

  await t.test("a whole turn", async () => {
    await phone.talk(plain);
    await phone.loud(true);
    await phone.quiet();
  });
  await t.test("a reply that is talked over", async () => {
    await phone.talk(other);
    await phone.loud(true);
    await phone.talk(third);
    await eventually(async () => (await rig.prompts()).length, 3);
    await phone.quiet();
  });
  await t.test("a page that goes away in mid-sentence and in mid-reply", async () => {
    await phone.talk(plain);
    await phone.loud(true);
    await phone.open();
    await phone.handsFree();
    void phone.talk(long).catch(() => {});
    await phone.status("Hearing you");
    await phone.open();
    await phone.button("Start hands-free").waitFor();
  });
  await t.test("an engine that dies in mid-turn", async () => {
    await phone.handsFree();
    void phone.talk(long);
    await phone.status("Hearing you");
    // It is started again whenever it is wanted, so one death may go unnoticed.
    await eventually(async () => {
      spawnSync("pkill", ["-KILL", "-P", String(rig.voice.pid), "whisper-server"]);
      return rig.voice.log.some(l => l.includes("provider call failed") && l.includes("kind=transcription"));
    }, true);
  });

  const said = [...words.filter(w => w.text).map(w => w.text!), ...(await rig.messages()).map(m => m.body)];
  const log = rig.voice.log.join("\n");
  await t.test("the search would find words that were kept", () => {
    assert.ok(finds(said, `x ${(words.find(w => w.file === plain)!.text!)} y`).length);
    assert.ok(files(join(rig.box.home, "state")).concat(files(join(rig.box.home, "data"))).some(f => finds(said, readFileSync(f, "latin1")).length), "Console keeps its history");
  });
  await t.test("no words in Slop Voice's debug log or metrics", async () => {
    assert.ok(log.includes("provider call done"));
    assert.deepEqual(finds(said, log), []);
    assert.deepEqual(finds(said, await rig.voice.scrape()), []);
  });
  await t.test("no words or sound in what Slop Voice wrote", () => {
    const wrote = [rig.voice.home, join(homedir(), ".local/share/slop-voice")].flatMap(files).filter(f => statSync(f).mtimeMs > started);
    t.diagnostic(`files written: ${wrote.map(f => f.replace(rig.voice.home, "")).join(", ") || "none"}`);
    for (const file of wrote) {
      assert.deepEqual(finds(said, readFileSync(file, "latin1")), [], file);
      assert.ok(statSync(file).size < 20_000, `${file} is large enough for sound`);
    }
  });
  await t.test("no words in the browser's storage", async () => {
    const kept = await phone.page.evaluate(async () => JSON.stringify([
      Object.entries(localStorage), Object.entries(sessionStorage), await indexedDB.databases(),
      await Promise.all((await caches.keys()).map(async name => (await (await caches.open(name)).keys()).map(r => r.url))),
    ]));
    assert.deepEqual(finds(said, kept), []);
  });
  await t.test("no attempt to reach another machine", () => assert.equal(rig.voice.escapes(), 0));
}

// The last transcription that was done, by its profile.
const transcribers = (rig: Rig) => rig.voice.log.flatMap(l => /call done" kind=transcription profile=(\w+)/.exec(l)?.[1] ?? []);

async function reloads(t: TestContext) {
  const data = join(process.env.TMPDIR ?? "/var/tmp", `acceptance-data-${process.pid}`);
  t.after(() => rmSync(data, { recursive: true, force: true }));
  mkdirSync(data);
  // Copies, so that damaging one leaves the installed models alone.
  execFileSync("cp", ["-r", "--reflink=auto", join(homedir(), ".local/share/slop-voice"), data]);
  const rig = await rigFor(t, { data });
  const { voice } = rig;
  const small = "{adapter: whisper.cpp, model: whisper-small-en, device: gpu}";
  await rig.start();
  const phone = await Phone.open(t, rig);
  await phone.open();
  await phone.handsFree();

  await t.test("installing a model doesn't use it", async () => {
    const before = voice.log.length;
    const { failed, said } = await voice.cli("model", "install", "whisper-small-en");
    assert.equal(failed, false, said);
    assert.equal(voice.log.slice(before).some(l => l.includes("provider loaded")), false);
    await phone.talk(plain);
    await phone.loud(true);
    assert.deepEqual(transcribers(rig), ["first"]);
    await phone.quiet();
  });
  await t.test("a reload during a turn: that turn finishes as it began, the next has the new model", async () => {
    voice.configure({ transcriber: "second", second: small });
    const speaking = phone.talk(long);
    await phone.status("Hearing you");
    const { failed, said } = await voice.cli("config", "reload");
    assert.equal(failed, false, said);
    const reloadedAt = voice.log.findIndex(l => l.includes("configuration reloaded"));
    await speaking;
    await phone.loud(true);
    assert.ok(voice.log.findLastIndex(l => l.includes("kind=transcription profile=first")) > reloadedAt, "the reload came before the turn's end");
    await phone.quiet();
    await phone.talk(other);
    await phone.loud(true);
    assert.deepEqual(transcribers(rig), ["first", "first", "second"]);
    await phone.quiet();
  });
  for (const [name, spoil] of [
    ["a damaged model", () => {
      const file = files(join(data, "slop-voice/models/whisper-large-v3-turbo")).toSorted((a, b) => statSync(b).size - statSync(a).size)[0];
      writeFileSync(file, "damaged");
      voice.configure({ transcriber: "first", second: small });
    }],
    ["a config with a mistake", () => writeFileSync(voice.config, "selected: {transcription: nobody}\n")],
  ] as [string, () => void][]) {
    // oxlint-disable-next-line no-await-in-loop -- each goes on from the last
    await t.test(`${name} fails the reload and changes nothing`, async () => {
      const before = transcribers(rig).length;
      spoil();
      const { failed, said } = await voice.cli("config", "reload");
      assert.equal(failed, true);
      t.diagnostic(said.trim());
      await phone.talk(third);
      await phone.loud(true);
      assert.deepEqual(transcribers(rig).slice(before), ["second"]);
      await phone.quiet();
    });
  }
  await t.test("all in one conversation, with the microphone opened once", async () => {
    assert.equal((await rig.prompts()).length, 5);
    assert.equal(await phone.opened(), 1);
  });
}

async function recovers(t: TestContext) {
  const rig = await rigFor(t);
  const { voice } = rig;
  await rig.start();
  await voice.stop();
  const phone = await Phone.open(t, rig);
  const talk = phone.button("Start hands-free");
  const menu = phone.page.getByRole("link", { name: "Voice", exact: true });

  await t.test("offline at the start: no voice controls, and typing works", async () => {
    await phone.open();
    await phone.status(/Can’t reach Slop Voice/);
    assert.equal(await talk.count(), 0);
    await phone.page.getByRole("textbox", { name: "Type to Acceptance" }).fill("Typed while voice was away.");
    await phone.button("Send").tap();
    await eventually(async () => (await rig.prompts()).length, 1);
  });
  await t.test("running without its models: still no controls", async () => {
    voice.configure({ transcriber: "second", second: "{adapter: whisper.cpp, model: whisper-small-en, device: gpu}" });
    await voice.start();
    await phone.status(/isn’t working on the server|getting ready/);
    assert.equal(await talk.count(), 0);
    assert.equal(await menu.count(), 0);
    await voice.stop();
  });
  await t.test("controls come with readiness, without a reload", async () => {
    voice.configure();
    await phone.page.evaluate(() => Object.assign(window, { same: true }));
    await voice.start();
    await talk.waitFor();
    assert.equal(await phone.page.evaluate(() => "same" in window), true);
    assert.equal(await phone.opened(), 0);
  });
  await t.test("lost during a turn: the agent works on, the microphone goes off and stays off", async () => {
    const chat = await rig.create("Migration", "acceptance/work");
    await phone.open(chat);
    await phone.handsFree();
    await phone.talk(plain);
    const live = async () => (await rig.call("GetChat", { id: chat })).chat;
    await eventually(async () => (await live()).live ?? false, true);
    const { turnId } = await live();
    const steps = async () => (await rig.messages(chat)).filter(m => m.role === "assistant").length;
    await voice.stop();
    await phone.status(/The connection to Slop Voice was lost/);
    // The tone that tells of it is short. What was being said would last longer.
    await phone.page.waitForFunction(() => !window.acceptance.loud(), undefined, { timeout: 1500 });
    const before = await steps();
    await eventually(async () => await steps() > before, true);
    assert.equal(await phone.page.evaluate(() => window.acceptance.loud()), false);
    await voice.start();
    await phone.status(/microphone is off/);
    await talk.waitFor();
    assert.equal(await phone.opened(), 1);
    assert.equal((await live()).turnId, turnId);
    assert.equal(phone.cancelled, 0);
    assert.equal((await rig.prompts(chat)).length, 1);
    const shown = await phone.page.locator(".voice-messages article").allTextContents();
    assert.equal(shown.filter(s => s.includes("Step 1 of")).length, 1);
    // Off for good: nothing is heard without a tap.
    await phone.talk(other).catch(() => {});
    assert.equal((await rig.prompts(chat)).length, 1);
    await talk.tap();
    await eventually(() => phone.opened(), 2);
  });
}

// hearsItself has the microphone hear the tone and the words in full, as if the
// phone took nothing of its own sound away.
async function hearsItself(t: TestContext) {
  const rig = await rigFor(t);
  await rig.start();
  const phone = await Phone.open(t, rig);
  const chat = await rig.create("Slow", "acceptance/slow");
  await phone.open(chat);
  await phone.handsFree();
  await phone.page.evaluate(() => window.acceptance.hearItself());
  for (const [i, clip] of [plain, other, third].entries()) {
    await phone.talk(clip); // oxlint-disable-line no-await-in-loop -- one turn after another
    await eventually(async () => (await rig.prompts(chat)).length, i + 1); // oxlint-disable-line no-await-in-loop -- as above
    assert.equal(await phone.page.evaluate(() => window.acceptance.tones()), 1); // oxlint-disable-line no-await-in-loop -- as above
    await phone.loud(true); // oxlint-disable-line no-await-in-loop -- the words
    // Time for them to be written down, and sent if they were taken for the user's.
    await phone.page.waitForTimeout(5000); // oxlint-disable-line no-await-in-loop -- as above
    assert.equal((await rig.prompts(chat)).length, i + 1); // oxlint-disable-line no-await-in-loop -- as above
    await phone.button("Cancel turn").tap(); // oxlint-disable-line no-await-in-loop -- as above
    await eventually(async () => !(await rig.call("GetChat", { id: chat })).chat.live, true); // oxlint-disable-line no-await-in-loop -- as above
  }
  const loudest = await phone.page.evaluate(() => window.acceptance.loudest());
  assert.ok(loudest > 0.1, `the microphone heard the page at ${loudest}`);
  // More than were said are the page's own words, which it knew again.
  t.diagnostic(`loudest: ${loudest.toFixed(2)}, utterances: ${writtenDown(rig.voice.log).length}, prompts: ${(await rig.prompts(chat)).length}`);
}

// byHand is a phone whose own microphone hears a recording.
async function byHand(t: TestContext) {
  const results = join(process.env.TMPDIR ?? "/var/tmp", `acceptance-by-hand-${process.pid}.ndjson`);
  t.after(() => rmSync(results, { force: true }));
  const rig = await rigFor(t, { results });
  await rig.start();
  const phone = await Phone.open(t, rig, join(clips, plain));
  return { rig, phone, panel: phone.page.locator("#acceptance"), recorded: () => readFileSync(results, "utf8").trim().split("\n").map(l => JSON.parse(l)) };
}

// What the guide offers a person on a phone uses the phone's own microphone.
async function leavesTheMicrophone(t: TestContext) {
  const { rig, phone, panel, recorded } = await byHand(t);

  await t.test("the page as it is, also after a timed run and a reload", async () => {
    await phone.open(undefined, "latency:1:0");
    await panel.waitFor();
    await phone.open(undefined, "off");
    await phone.button("Start hands-free").waitFor();
    assert.equal(await panel.count(), 0);
    await phone.page.reload();
    await phone.button("Start hands-free").waitFor();
    assert.equal(await panel.count(), 0);
    assert.equal(await phone.opened(), 0);
  });
  await t.test("reading aloud: heard by the microphone, scored, and not kept", async () => {
    await phone.page.goto(`${rig.address}/acceptance/`);
    await phone.page.getByRole("link", { name: "20 sentences in a quiet room" }).tap();
    await phone.button("Start hands-free").tap();
    await panel.getByText(/^1 of 20/).waitFor();
    await panel.getByText(/Heard: \w+/).waitFor();
    await panel.getByRole("button", { name: "Next" }).tap();
    await panel.getByText(/^2 of 20/).waitFor();
    await panel.getByRole("button", { name: "Skip" }).waitFor();
    const [{ server, ...read }, ...more] = recorded().filter(r => r.kind === "read");
    assert.ok(server.server_transcription > 0);
    assert.equal(more.length, 0);
    assert.deepEqual({ ...read, wrong: read.wrong > 0 }, { kind: "read", set: "quiet", i: 0, turns: 1, words: read.words, wrong: true });
  });
}

// The clip is none of the sentences, so it counts as somebody else's.
async function sits(t: TestContext) {
  const { rig, phone, panel, recorded } = await byHand(t);
  const steps = () => recorded().filter(r => r.kind === "step");

  await t.test("a part to listen to plays a reply at a tap, and keeps how it sounded", async () => {
    await phone.page.goto(`${rig.address}/acceptance/`);
    await phone.page.getByRole("link", { name: "1. Listen" }).tap();
    await panel.getByRole("button", { name: "1", exact: true }).tap();
    await panel.getByText("1 of 4").waitFor();
    await panel.getByRole("button", { name: "Play" }).tap();
    await phone.button("Stop speaking").waitFor();
    await panel.getByRole("button", { name: "Smooth" }).tap();
    await panel.getByText("2 of 4").waitFor();
    assert.deepEqual(steps().map(s => [s.name, s.choice]), [["short", "Smooth"]]);
  });
  await t.test("a part to talk to shows what was sent, and keeps only counts", async () => {
    await phone.page.goto(`${rig.address}/acceptance/`);
    await phone.page.getByRole("link", { name: "2. Talk" }).tap();
    await phone.button("Start hands-free").tap();
    await panel.getByText(/Sent: \w+/).waitFor();
    await panel.getByRole("button", { name: "Next" }).tap();
    await panel.getByText("2 of 9").waitFor();
    const { sent, held, utterances, ...rest } = steps().at(-1);
    assert.equal(sent.own, 0);
    assert.ok(sent.other >= 1);
    assert.deepEqual(held, { own: 0, other: 0 });
    assert.ok(utterances[0].levelDb < 0);
    assert.deepEqual(finds([words.find(w => w.file === plain)!.text!], JSON.stringify(rest)), []);
  });
  // Nobody talks over the reply here, as when somebody is slow to read.
  await t.test("a step to talk over a reply starts that reply itself, and again if it was missed", async () => {
    await phone.page.goto(`${rig.address}/acceptance/`);
    await phone.page.getByRole("link", { name: "4. Commands" }).tap();
    await phone.button("Start hands-free").tap();
    await panel.getByText("Say this, and wait until it talks:").waitFor();
    await panel.getByText("Now, while it is talking, say:").waitFor();
    await phone.button("Stop speaking").waitFor();
    await panel.getByText("It finished before you spoke.").waitFor();
    await panel.getByRole("button", { name: "I heard nothing" }).tap();
    await panel.getByText("2 of 9").waitFor();
    const { talkedOver, missed, choice, audible } = steps().at(-1);
    assert.deepEqual({ talkedOver, missed, choice, replies: audible.length }, { talkedOver: false, missed: 1, choice: "I heard nothing", replies: 1 });
  });
}

const all: [string, (t: TestContext) => Promise<void>][] = [
  ["Slop Voice keeps what is said to itself", keepsPrivate],
  ["models and configuration change while it runs", reloads],
  ["voice goes away and comes back", recovers],
  ["the page takes neither its tone nor its words for the user's", hearsItself],
  ["a person's runs leave the microphone alone", leavesTheMicrophone],
  ["the short sitting leads through its steps", sits],
];
for (const [name, check] of all) void test(name, { timeout: 600_000 }, check);
