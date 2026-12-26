import { afterAll, beforeAll, describe, expect, it } from "vitest";
import { PhoneBench, type Phone } from "./phone";
import type { VoiceBench } from "./voice";

const long = "It goes on for a few lines, as a reply does. ".repeat(8);
const timeout = 30_000;
const sentAt = "2026-01-01T12:00:00Z";
const asks = (id: string) => ({ id, role: "user", text: `Question ${id}?`, sentAt, turn: id });
const answers = (id: string, turn: string, text = long) => ({ id, role: "assistant", text: `Answer ${id}. ${text}`, sentAt, turn });

let bench: PhoneBench;
beforeAll(async () => { bench = await PhoneBench.start(); }, 30_000);
afterAll(() => bench.close());

type Update = Parameters<VoiceBench["chat"]["update"]>;

class VoicePhone {
  readonly phone: Phone;

  private constructor(phone: Phone) {
    this.phone = phone;
  }

  static async open() {
    const phone = await bench.open("voice", "Conversation");
    await phone.page.getByRole("button", { name: "Hold to talk" }).waitFor();
    await phone.page.evaluate(async () => {
      window.bench.chat.give({ kind: "status", status: "live" });
      await window.bench.connect();
    });
    return new VoicePhone(phone);
  }

  get latest() {
    return this.phone.page.getByRole("button", { name: /^Jump to latest/ });
  }

  update(...change: Update) {
    return this.phone.page.evaluate(([chat, messages]) => window.bench.chat.update(chat, messages), change);
  }

  // The last message is the same one, with more in it.
  async grow(id: string, text: string) {
    await this.phone.page.evaluate(([message]) => {
      const { chat, messages } = window.bench.state;
      window.bench.chat.give({ kind: "history", chat: chat!, messages: messages.map(each => each.id === message.id ? message : each), cursor: message.id });
    }, [answers(id, "13", text)]);
    await this.phone.list.getByText(text.slice(-20)).last().waitFor();
  }
}

// Everything that changes the page's layout on its own, in the order that a
// spoken turn does it.
const happenings: [string, (voice: VoicePhone) => Promise<unknown>][] = [
  ["a message of the user's", voice => voice.update({ working: true, turn: "13" }, [asks("13")])],
  ["a reply", voice => voice.update({}, [answers("14", "13")])],
  ["the reply growing", voice => voice.grow("14", long.repeat(3) + "And that is the end of it.")],
  ["the bars and the keyboard taking room", ({ phone }) => phone.resize(-230)],
  ["the keyboard going", ({ phone }) => phone.resize(0)],
  ["the bars going", ({ phone }) => phone.resize(56)],
  ["the bars coming back", ({ phone }) => phone.resize(0)],
  ["a reply being read aloud", async ({ phone }) => {
    await phone.page.evaluate(() => window.bench.say("Go on."));
    const turn = String(9 + await phone.page.evaluate(() => window.bench.chat.sent.length));
    await phone.page.evaluate(([prompt, reply]) => window.bench.chat.update({}, [prompt, reply]),
      [asks(turn), answers("30", turn)]);
    await phone.page.getByRole("button", { name: "Stop speaking" }).waitFor();
  }],
  ["the reading ending", async ({ phone }) => {
    await phone.page.getByRole("button", { name: "Stop speaking" }).evaluate((button: HTMLElement) => button.click());
    await phone.page.getByText("The microphone is off.").waitFor();
  }],
  ["the microphone opening", ({ phone }) => phone.page.evaluate(() => window.bench.hold())],
  ["what was said being discarded, with a notice", async ({ phone }) => {
    await phone.page.evaluate(() => window.bench.desk.discard());
    await phone.page.getByText("Discarded. Nothing was sent.").waitFor();
  }],
];

describe.concurrent("the Voice page on a phone", () => {
  it("opens at the end and stays there, whatever changes", async () => {
    const voice = await VoicePhone.open();
    await voice.phone.isAtEnd("opened");
    for (const [name, happen] of happenings) {
      // oxlint-disable-next-line no-await-in-loop -- one after another
      await happen(voice);
      await voice.phone.isAtEnd(name); // oxlint-disable-line no-await-in-loop -- as above
    }
    expect(await voice.latest.count()).toBe(0);
  }, timeout);

  it("moves nothing that is being read once scrolled up, and says what is new", async () => {
    const voice = await VoicePhone.open();
    const { phone, latest } = voice;
    await phone.drag(300);
    await phone.drag(200);
    expect(await latest.textContent()).toBe("Jump to latest");
    const still = await phone.reading();
    for (const [name, happen] of happenings) {
      await happen(voice); // oxlint-disable-line no-await-in-loop -- one after another
      await still(name); // oxlint-disable-line no-await-in-loop -- as above
    }
    expect(await latest.textContent()).toBe("Jump to latest (New messages)");
    await latest.tap();
    await phone.isAtEnd("jumped");
    expect(await latest.count()).toBe(0);
    await voice.update({}, [asks("31"), answers("32", "31")]);
    await phone.isAtEnd("a message after the jump");
  }, timeout);

  it("isn't put back to following by the page getting taller", async () => {
    const voice = await VoicePhone.open();
    const { phone, latest } = voice;
    await phone.drag(60);
    await latest.waitFor();
    // More room than there is below what is read.
    await phone.resize(150);
    await phone.resize(0);
    const still = await phone.reading();
    await voice.update({}, [asks("13"), answers("14", "13")]);
    await still("a new message");
    expect(await latest.textContent()).toBe("Jump to latest (New messages)");
  }, timeout);

  it("goes to the latest though the list has moved since it last heard", async () => {
    const { phone, latest } = await VoicePhone.open();
    await phone.drag(200);
    await latest.waitFor();
    // As in a glide: the tap comes ahead of the scroll event.
    await latest.evaluate((button: HTMLElement) => {
      document.querySelector(".voice-messages")!.scrollTop -= 100;
      button.click();
    });
    await phone.isAtEnd("jumped");
    expect(await latest.count()).toBe(0);
  }, timeout);

  it("follows again once scrolled to the end by hand", async () => {
    const voice = await VoicePhone.open();
    const { phone, latest } = voice;
    await phone.drag(200);
    await latest.waitFor();
    await phone.drag(-400);
    await phone.drag(-400);
    await phone.isAtEnd("scrolled down");
    expect(await latest.count()).toBe(0);
    await voice.update({}, [asks("13"), answers("14", "13")]);
    await phone.isAtEnd("a new message");
  }, timeout);
});

const write = (phone: Phone, text: string) => phone.page.evaluate(entry => window.write(entry), text);

describe.concurrent("a worker's transcript on a phone", () => {
  it("follows until scrolled up, and again once back at the end", async () => {
    const phone = await bench.open("transcript", "Transcript");
    const status = (text: RegExp) => phone.page.getByRole("status").filter({ hasText: text }).waitFor();
    await status(/^Live$/);
    await phone.isAtEnd("opened");
    await phone.resize(-230);
    await phone.isAtEnd("the keyboard");
    await write(phone, "First. " + long);
    await phone.list.getByText(/^First/).waitFor();
    await phone.isAtEnd("a new entry");
    await phone.resize(0);
    await status(/^Live$/);

    await phone.drag(200);
    await status(/^Follow paused$/);
    const still = await phone.reading();
    await write(phone, "Second. " + long);
    await phone.page.getByRole("button", { name: "Jump to latest (1 new)" }).waitFor();
    await still("a new entry");
    await phone.resize(-230);
    await still("the keyboard");
    await phone.resize(0);

    await phone.drag(-400);
    await phone.drag(-400);
    await status(/^Live$/);
    await phone.list.getByText(/^Second/).waitFor();
    await phone.isAtEnd("followed again");
  }, timeout);
});
