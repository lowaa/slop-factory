import assert from "node:assert/strict";
import { randomUUID } from "node:crypto";
import type { TestContext } from "node:test";
import { chromium, type Page } from "playwright";
import { eventually, scenario, stepTimeout, type Fixture } from "./fixture.ts";
import { gateway, origin, voiceOrigin } from "./gateway.ts";
import { countMicrophones, microphone, SlopVoice } from "./slop_voice.ts";

// VoiceTab is a person with a phone.
class VoiceTab {
  readonly page: Page;
  // Every text that the page asked to be read aloud.
  readonly spoken: string[] = [];
  // Bytes sent to Slop Voice since the last press.
  private sent = 0;

  constructor(page: Page) {
    this.page = page;
    page.on("websocket", socket => {
      if (new URL(socket.url()).origin !== voiceOrigin.replace("https", "wss")) return;
      socket.on("framesent", ({ payload }) => {
        this.sent += payload.length;
        const reply = /echo:[^:]*/.exec(payload.toString());
        if (reply) this.spoken.push(reply[0]);
      });
    });
  }

  get talk() {
    return this.page.getByRole("button", { name: /^(Hold to talk|Let go to send)$/ });
  }

  status(text: string | RegExp) {
    return this.page.getByRole("status").filter({ hasText: text }).waitFor();
  }

  says(text: string) {
    return this.page.getByRole("region", { name: "Conversation" }).getByText(text).first().waitFor();
  }

  microphones() {
    return this.page.evaluate(() => window.microphones());
  }

  async hold() {
    const box = (await this.talk.boundingBox())!;
    await this.page.mouse.move(box.x + box.width / 2, box.y + box.height / 2);
    this.sent = 0;
    await this.page.mouse.down();
    await this.status(/^Listening$/);
    assert.equal(await this.microphones(), 1);
  }

  // Resolves once this much speech has gone out since the press.
  sentSeconds(seconds: number) {
    return eventually(async () => this.sent > seconds * 32_000, true);
  }

  // Half a second, which is long enough to be taken for speech.
  async utter() {
    await this.hold();
    // Looked at in every frame, as Chromium's microphone only beeps.
    await this.page.waitForFunction(() => Number(document.querySelector("[role=meter]")?.getAttribute("aria-valuenow")) > 0);
    await this.sentSeconds(0.5);
    await this.page.mouse.up();
    assert.equal(await this.microphones(), 0);
  }
}

const heard = ["Summarise the review.", "Merge ticket 1.", "Say this once."];

// Desk is the whole of it: the daemon, its gateway, Slop Voice and the phone.
class Desk {
  readonly voice: SlopVoice;
  readonly proxy: Awaited<ReturnType<typeof gateway>>;
  readonly page: Page;
  readonly tab: VoiceTab;
  readonly errors: Error[] = [];
  readonly #backend: string;
  chat = "";

  private constructor(backend: string, voice: SlopVoice, proxy: Desk["proxy"], page: Page) {
    this.#backend = backend;
    this.voice = voice;
    this.proxy = proxy;
    this.page = page;
    this.tab = new VoiceTab(page);
    page.on("pageerror", error => this.errors.push(error));
  }

  static async open(t: TestContext, box: Fixture) {
    const daemon = await box.start(false, "0", origin);
    t.after(() => daemon.stop());
    const voice = new SlopVoice(box, [origin]);
    t.after(() => voice.stop());
    const proxy = await gateway(box.home, daemon.origin);
    t.after(() => proxy.close());
    Object.assign(proxy.state, { admitted: true, oldWorker: false });
    const browser = await chromium.launch({ args: [...proxy.args, ...microphone] });
    t.after(() => browser.close());
    const context = await browser.newContext({ viewport: { width: 360, height: 720 }, isMobile: true, hasTouch: true });
    context.setDefaultTimeout(stepTimeout);
    await context.addCookies([proxy.cookie]);
    const page = await context.newPage();
    await countMicrophones(page);
    return new Desk(daemon.origin, voice, proxy, page);
  }

  async call(method: string, body: object) {
    const response = await fetch(`${this.#backend}/api/slopbot.web.v1.ChatService/${method}`, {
      method: "POST", body: JSON.stringify(body),
      headers: { "Connect-Protocol-Version": "1", "Content-Type": "application/json", Origin: this.#backend },
    });
    assert.equal(response.status, 200, method);
    return response.json();
  }

  async create(title: string): Promise<string> {
    const { chat } = await this.call("CreateChat", { requestId: randomUUID(), title, scope: { kind: "global" }, settings: { model: "fixture/echo" } });
    return chat.id;
  }

  async stored(): Promise<{ role: string; body: string }[]> {
    return (await this.call("GetChat", { id: this.chat, pageSize: 100 })).messages ?? [];
  }

  async prompts() {
    return (await this.stored()).filter(m => m.role === "user").map(m => m.body);
  }

  idle() {
    return eventually(async () => Boolean((await this.call("GetChat", { id: this.chat })).chat.live), false);
  }
}

async function offered({ page, proxy, voice, tab }: Desk) {
  await page.goto(origin + "/manage/?view=settings&menu=open");
  await page.getByRole("link", { name: "Settings" }).waitFor();
  assert.equal(await page.getByRole("link", { name: "Voice" }).count(), 0);
  proxy.state.voice = await voice.start(heard);
  await page.getByRole("link", { name: "Voice" }).waitFor();
  assert.equal(tab.spoken.length, 0);
}

async function opened({ page, tab, chat }: Desk) {
  await page.goto(`${origin}/manage/?view=chat&chat=${chat}&menu=open`);
  await page.getByRole("link", { name: "Voice" }).tap();
  await page.waitForURL(new RegExp(`view=voice.*chat=${chat}`));
  await tab.says("Typed before");
  await tab.status("The microphone is off.");
  assert.equal(await page.evaluate(() => window.microphonesOpened()), 0);
}

async function wholeTurn(desk: Desk) {
  const { tab } = desk;
  await tab.utter();
  await tab.says("echo:Summarise the review.");
  await eventually(async () => tab.spoken.join(), "echo:Summarise the review.");
  await tab.status("The microphone is off.");
  assert.deepEqual((await desk.stored()).map(m => m.role), ["user", "assistant", "user", "assistant"]);
  assert.deepEqual(await desk.prompts(), ["Typed before", "Summarise the review."]);
  await tab.says("echo:Typed before");
}

async function hardToUndo(desk: Desk) {
  const { page, tab } = desk;
  await tab.utter();
  await page.getByRole("heading", { name: "Is this right?" }).waitFor();
  await page.getByRole("list", { name: "Tickets named" }).getByText("Fix the login page").waitFor();
  assert.ok(await tab.talk.isDisabled());
  assert.equal((await desk.prompts()).length, 2);
  await page.getByRole("button", { name: "Send" }).tap();
  await eventually(async () => tab.spoken.at(-1), "echo:Merge ticket 1.");
  assert.equal((await desk.prompts()).at(-1), "Merge ticket 1.");
}

async function lostAnswer(desk: Desk) {
  const { page, proxy, tab } = desk;
  proxy.chat.loseReceipt = true;
  await tab.utter();
  await eventually(async () => tab.spoken.at(-1), "echo:Say this once.");
  assert.equal(proxy.chat.loseReceipt, false);
  assert.equal(await page.getByRole("button", { name: "Try again" }).count(), 0);
  assert.equal((await desk.prompts()).filter(text => text === "Say this once.").length, 1);
}

async function dropped({ page, tab, voice }: Desk) {
  await tab.hold();
  await page.mouse.move(180, 200);
  await page.getByText("Discarded. Nothing was sent.").waitFor();
  assert.equal(await tab.microphones(), 0);
  await page.mouse.up();
  await tab.hold();
  await voice.stop();
  await tab.status(/The connection to Slop Voice was lost/);
  assert.equal(await tab.microphones(), 0);
  await page.mouse.up();
  await tab.says("echo:Typed before");
  await page.getByRole("link", { name: "Type instead" }).waitFor();
}

async function back(desk: Desk) {
  const { tab, voice } = desk;
  await voice.start(["After the loss."]);
  await tab.talk.waitFor();
  assert.equal(await tab.microphones(), 0);
  await tab.utter();
  await eventually(async () => tab.spoken.at(-1), "echo:After the loss.");
  assert.deepEqual(await desk.prompts(), ["Typed before", "Summarise the review.", "Merge ticket 1.", "Say this once.", "After the loss."]);
  assert.equal(tab.spoken.length, 4);
}

// A phone that is busy for longer than the server lets speech go unconfirmed.
async function frozen({ page, tab, voice }: Desk) {
  await voice.stop();
  await voice.start(["While it was frozen."]);
  await tab.talk.waitFor();
  await tab.hold();
  await page.evaluate(() => {
    const end = performance.now() + 3000;
    while (performance.now() < end) { /* nothing else runs */ }
  });
  await tab.sentSeconds(3);
  await page.mouse.up();
  await eventually(async () => tab.spoken.at(-1), "echo:While it was frozen.");
}

async function reloaded({ page, tab, chat }: Desk) {
  await page.reload();
  await tab.says("echo:After the loss.");
  await tab.status("The microphone is off.");
  assert.equal(new URL(page.url()).searchParams.get("chat"), chat);
  assert.equal(tab.spoken.length, 4);
  assert.equal(await page.evaluate(() => window.microphonesOpened()), 0);
}

async function lastUsed({ page, tab, chat }: Desk) {
  await page.goto(origin);
  await page.waitForURL(origin + "/manage/");
  await page.goto(origin + "/manage/?view=voice");
  await page.waitForURL(new RegExp(`chat=${chat}`));
  await tab.says("echo:After the loss.");
}

const steps: [string, (desk: Desk) => Promise<void>][] = [
  ["offers voice only once there is a Slop Voice, without a reload", offered],
  ["opens a conversation with the microphone off", opened],
  ["takes what is said to the agent and reads the reply aloud", wholeTurn],
  ["asks before a command that is hard to undo", hardToUndo],
  ["sends once when the answer is lost", lostAnswer],
  ["drops what is slid away, and what was being said when voice went", dropped],
  ["comes back without a reload, for the next press", back],
  ["reads out nothing old after a reload, on the same conversation", reloaded],
  ["opens the conversation last used when none is named", lastUsed],
  ["keeps what was said while the page was frozen", frozen],
];

await scenario("a spoken turn on the Voice page of a phone", async (t, box) => {
  box.options.voice = { [origin]: voiceOrigin };
  const desk = await Desk.open(t, box);
  box.cli("ticket", "create", "--title", "Fix the login page", "--repo", "sample");
  desk.chat = await desk.create("Review");
  // Newer, and used less recently.
  await desk.create("Never used");
  await desk.call("SendPrompt", { id: desk.chat, requestId: randomUUID(), text: "Typed before", action: "PROMPT_ACTION_SEND" });
  await desk.idle();
  for (const [name, step] of steps) {
    // Each goes on from the last, so a failure ends them.
    let done = false;
    // oxlint-disable-next-line no-await-in-loop -- one after another
    await t.test(name, async () => {
      await step(desk);
      done = true;
    });
    if (!done) break;
  }
  assert.deepEqual(desk.errors, []);
});
