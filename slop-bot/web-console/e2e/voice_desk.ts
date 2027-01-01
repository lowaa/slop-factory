import assert from "node:assert/strict";
import { randomUUID } from "node:crypto";
import type { TestContext } from "node:test";
import { chromium, type Page } from "playwright";
import { eventually, stepTimeout, type Fixture } from "./fixture.ts";
import { gateway, origin, voiceOrigin } from "./gateway.ts";
import { countMicrophones, microphone, SlopVoice } from "./slop_voice.ts";

// VoiceTab is a person with a phone.
export class VoiceTab {
  readonly page: Page;
  // Every reply that the page asked to be read aloud.
  readonly spoken: string[] = [];
  // Everything it asked to be read aloud, whatever that was.
  private aloud = "";
  // Bytes sent to Slop Voice since the last press.
  private sent = 0;

  constructor(page: Page) {
    this.page = page;
    page.on("websocket", socket => {
      if (new URL(socket.url()).origin !== voiceOrigin.replace("https", "wss")) return;
      socket.on("framesent", ({ payload }) => {
        this.sent += payload.length;
        this.aloud += payload.toString();
        const reply = /echo:[^:]*/.exec(payload.toString());
        if (reply) this.spoken.push(reply[0]);
      });
    });
  }

  get talk() {
    return this.page.getByRole("button", { name: /^(Hold to (talk|answer)|Let go to (send|answer))$/ });
  }

  status(text: string | RegExp) {
    return this.page.getByRole("status").filter({ hasText: text }).waitFor();
  }

  says(text: string) {
    return this.page.getByRole("region", { name: "Conversation" }).getByText(text).first().waitFor();
  }

  // Resolves once the page has said this aloud, and forgets it.
  async announces(text: string | RegExp) {
    await eventually(async () => typeof text === "string" ? this.aloud.includes(text) : text.test(this.aloud), true);
    this.aloud = "";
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

  // Resolves once this much more has gone out.
  sends(seconds: number) {
    this.sent = 0;
    return this.sentSeconds(seconds);
  }

  // Half a second, which is long enough to be taken for speech.
  async utter() {
    await this.hold();
    // Looked at in every frame, as Chromium's microphone only beeps.
    await this.page.waitForFunction(() => Number(document.querySelector("[role=meter]")?.getAttribute("aria-valuenow")) > 0);
    await this.sentSeconds(0.5);
    await this.page.mouse.up();
    await eventually(() => this.microphones(), 0); // once it has given the end of it
  }
}

// Desk is the whole of it: the daemon, its gateway, Slop Voice and the phone.
export class Desk {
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

  // Before the page's own scripts come those of prepare.
  static async open(t: TestContext, box: Fixture, prepare: ((page: Page) => Promise<unknown>)[] = []) {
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
    // oxlint-disable-next-line no-await-in-loop -- in this order
    for (const script of [...prepare, countMicrophones]) await script(page);
    return new Desk(daemon.origin, voice, proxy, page);
  }

  private post(method: string, body: object) {
    return fetch(`${this.#backend}/api/slopbot.web.v1.ChatService/${method}`, {
      method: "POST", body: JSON.stringify(body),
      headers: { "Connect-Protocol-Version": "1", "Content-Type": "application/json", Origin: this.#backend },
    });
  }

  async call(method: string, body: object) {
    const response = await this.post(method, body);
    assert.equal(response.status, 200, method);
    return response.json();
  }

  async create(title: string, model = "fixture/echo", unnamed = false): Promise<string> {
    const { chat } = await this.call("CreateChat", { requestId: randomUUID(), title, unnamed, scope: { kind: "global" }, settings: { model } });
    return chat.id;
  }

  async setModel(model: string) {
    const { chat } = await this.call("GetChat", { id: this.chat });
    await this.call("UpdateChat", { id: this.chat, settings: { ...chat.settings, model } });
  }

  // type sends what nobody said, so that its reply isn't read aloud.
  type(text: string) {
    return this.call("SendPrompt", { id: this.chat, requestId: randomUUID(), text, action: "PROMPT_ACTION_SEND" });
  }

  async stored(chat = this.chat): Promise<{ role: string; body: string; action?: string }[]> {
    return (await this.call("GetChat", { id: chat, pageSize: 100 })).messages ?? [];
  }

  async prompts(chat = this.chat) {
    return (await this.stored(chat)).filter(m => m.role === "user").map(m => m.body);
  }

  idle() {
    return eventually(async () => Boolean((await this.call("GetChat", { id: this.chat })).chat.live), false);
  }

  // Stops what a chat is doing, and resolves once it does nothing. A stopped
  // turn stays live until it has wound up, so each is asked only once.
  async stop(chat: string) {
    let asked: string | undefined;
    await eventually(async () => {
      const { live, turnId } = (await this.call("GetChat", { id: chat })).chat;
      if (live && turnId && turnId !== asked) {
        asked = turnId;
        await this.stopTurn(chat, turnId);
      }
      return Boolean(live);
    }, false);
  }

  // The turn may end by itself before the request arrives, which is as good.
  private async stopTurn(id: string, turnId: string) {
    const response = await this.post("StopTurn", { id, turnId });
    if (response.status === 200) return;
    assert.equal((await response.json()).code, "failed_precondition", "StopTurn");
  }
}

export type Step = [string, (desk: Desk) => Promise<void>];

// Each step goes on from the last, so a failure ends them.
export async function follow(t: TestContext, desk: Desk, steps: Step[]) {
  for (const [name, step] of steps) {
    let done = false;
    // oxlint-disable-next-line no-await-in-loop -- one after another
    await t.test(name, async () => {
      await step(desk);
      done = true;
    });
    if (!done) break;
  }
  assert.deepEqual(desk.errors, []);
}
