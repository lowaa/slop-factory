import type { Opening } from "@slop-factory/voice";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { idle, reply, said, VoiceBench } from "../test/voice";
import { VoiceChatError, type ChatState, type VoiceMessage } from "./voice_chat";

let b: VoiceBench;
let openings: Opening[];
let suggested: (opening: Opening, signal?: AbortSignal) => Promise<string[]>;
beforeEach(() => {
  b = new VoiceBench();
  openings = [];
  suggested = () => Promise.resolve([]);
  b.transport.suggestNames = (opening, signal) => {
    openings.push(opening);
    return suggested(opening, signal);
  };
});
afterEach(() => { b.desk.leave(); });

const unnamed = (id: string, change: Partial<ChatState> = {}, ...asked: string[]) => {
  b.chat.add({ id, title: "New chat", unnamed: true, ...change });
  b.chat.snapshots[id].messages = asked.map((text, at) => said(String(100 + at), text));
};
const title = (id: string) => b.chat.recent.find(chat => chat.id === id)?.title;

// The daemon has what was asked, and says so.
async function asks(text: string, change: Partial<ChatState> = {}) {
  const { chat } = b.state;
  const { messages } = b.chat.snapshots[chat!.id];
  const next: VoiceMessage[] = [said(String(200 + messages.length), text)];
  b.chat.snapshots[chat!.id].messages = [...messages, ...next];
  b.chat.give({ kind: "update", chat: { ...chat!, ...change }, messages: next, cursor: next[0].id });
  await b.settle();
}

async function newChat() {
  await b.enter();
  await b.say("New chat.");
  b.chat.give({ kind: "status", status: "live" });
}

describe("a new chat", () => {
  it("is named by the model after what is asked first, once", async () => {
    suggested = () => Promise.resolve(["Mars", "Mars facts"]);
    await newChat();
    expect(b.chat.created).toMatchObject([{ title: "New chat", unnamed: true }]);
    expect(b.announced.at(-1)).toBe("New conversation: New chat.");
    await asks("Tell me about Mars");
    expect(openings).toEqual([{ asked: "Tell me about Mars", taken: [], consents: [] }]);
    expect(b.state.chat).toMatchObject({ title: "Mars", unnamed: false });
    expect(b.chat.renamed).toEqual([{ chat: "20", title: "Mars", ifUnnamed: true }]);
    await asks("And about Venus?");
    expect(b.chat.renamed).toHaveLength(1);
    expect(b.announced.at(-1)).toBe("New conversation: New chat."); // it says nothing of it
    b.desk.select("7");
    await b.settle();
    await b.say("Switch to the Mars chat");
    expect(b.state.chat?.id).toBe("20");
  });

  it("waits for something telling after a greeting", async () => {
    await newChat();
    await asks("Hello, can you hear me?");
    await asks("Testing, testing.");
    expect(openings).toEqual([]);
    expect(title("20")).toBe("New chat");
    await asks("What moons does Mars have?");
    expect(title("20")).toBe("Moons");
  });

  it("gets a word more than the name of another", async () => {
    b.chat.add({ id: "8", title: "Mars" });
    suggested = () => Promise.resolve(["Mars", "Mars moons"]);
    await newChat();
    await asks("What moons does Mars have?");
    expect(openings[0].taken).toEqual(["Mars"]);
    expect(title("20")).toBe("Mars moons");
  });

  it("stays as it is while each name is taken, and is named after the next thing", async () => {
    b.chat.add({ id: "8", title: "Mars" });
    await newChat();
    await asks("Tell me about Mars");
    expect(title("20")).toBe("New chat");
    await asks("How far is Venus?");
    expect(title("20")).not.toMatch(/New chat|^Mars$/);
  });

  it("takes the first telling words if the model fails, and shows no error", async () => {
    suggested = () => Promise.reject(new Error("down"));
    await newChat();
    await asks("Can you help me plan a birthday party?");
    expect(title("20")).toBe("Birthday party");
    expect(b.state.notice).toBeUndefined();
  });

  it("doesn't hold up the first answer: the model gives way to it", async () => {
    let gaveWay = false;
    suggested = (_, signal) => new Promise((_resolve, reject) => {
      signal!.addEventListener("abort", () => { gaveWay = true; reject(new Error("aborted")); });
    });
    await newChat();
    await b.say("Tell me about Mars");
    const asked = said("10", "Tell me about Mars", b.chat.sent[0].requestId);
    b.chat.snapshots["20"].messages = [asked];
    b.chat.give({ kind: "update", chat: { ...b.state.chat!, working: true, turn: "10" }, messages: [asked], cursor: "10" });
    await b.settle();
    expect([openings.length, gaveWay, title("20")]).toEqual([1, false, "New chat"]);
    b.chat.give({ kind: "update", chat: { ...b.state.chat!, working: false, turn: undefined }, messages: [reply("11", "10", "It is red.")], cursor: "11" });
    await b.settle();
    expect(b.spoken).toEqual(["It is red."]);
    expect([gaveWay, title("20")]).toEqual([true, "Mars"]);
  });

  it("keeps a name that the user gave, before or meanwhile", async () => {
    await newChat();
    await b.say("Call this chat Holiday.");
    await asks("Tell me about Mars");
    expect(title("20")).toBe("Holiday");
    expect(openings).toEqual([]);

    unnamed("30");
    b.desk.select("30");
    await b.settle();
    b.chat.renamings = [() => Promise.reject(new VoiceChatError("refused", "changed"))];
    await asks("Tell me about Venus");
    expect(b.chat.renamed.at(-1)).toEqual({ chat: "30", title: "Venus", ifUnnamed: true });
    expect([b.state.notice, b.chat.renamed.length]).toEqual([undefined, 2]);

    unnamed("40");
    b.desk.select("40");
    await b.settle();
    b.chat.recent = b.chat.recent.map(chat => chat.id === "40" ? { ...chat, title: "Seaside", unnamed: false } : chat);
    openings = [];
    await asks("Tell me about Jupiter", { title: "New chat", unnamed: true });
    expect(openings).toEqual([]);
  });

  it("isn't named over a name asked for as it is made", async () => {
    await b.enter();
    await b.say("New chat called Holiday");
    await b.say("New chat for the sample repo");
    expect(b.chat.created.map(chat => chat.unnamed)).toEqual([false, false]);
  });
});

describe("“the new chat”", () => {
  it("is the newest without a name", async () => {
    unnamed("8", { created: "2026-01-01T10:00:00Z" });
    unnamed("9", { created: "2026-01-01T11:00:00Z" });
    unnamed("10", { created: "2026-01-01T08:00:00Z" });
    for (const words of ["Switch to the new chat", "Open the new chat", "The new chat"]) {
      await b.enter(); // oxlint-disable-line no-await-in-loop -- one after another
      await b.say(words); // oxlint-disable-line no-await-in-loop -- one after another
      expect(b.state.chat?.id).toBe("9");
      b.desk.leave();
    }
    await b.enter("9");
    await b.say("Switch to the new chat");
    expect(b.state.announcement).toBe("You’re already in New chat.");
    expect(b.chat.created).toEqual([]);
  });

  it("leaves the older ones that have a time in their name to be chosen from", async () => {
    for (const id of ["8", "9"]) unnamed(id, { title: `Voice chat, 2${id} December at 12:05 pm` });
    await b.enter();
    await b.say("Switch to the voice chat");
    expect(b.state.command?.ask).toMatchObject({ kind: "which", choices: [{ id: "8" }, { id: "9" }] });
  });

  it("is made if there is none", async () => {
    await b.enter();
    await b.say("Open the new chat");
    expect(b.chat.created).toHaveLength(1);
  });
});

it("finds a chat by when it was made, after names", async () => {
  b.chat.add({ id: "8", title: "Mars", created: new Date(2026, 11, 27, 12, 5).toISOString() });
  b.chat.add({ id: "9", title: "Venus", created: new Date(2026, 11, 26, 9, 30).toISOString() });
  await b.enter();
  await b.say("Switch to the 27 December chat");
  expect(b.state.chat?.id).toBe("8");
  await b.say("Switch to the chat on 26 December");
  expect(b.state.chat?.id).toBe("9");
  b.desk.select("7");
  await b.settle();
  await b.say("Switch to the December chat");
  expect(b.state.command?.ask).toMatchObject({ kind: "which", choices: [{ id: "8" }, { id: "9" }] });
  await b.say("Cancel.");
  b.chat.add({ id: "10", title: "December budget" });
  await b.say("Switch to the December chat");
  expect(b.state.chat?.id).toBe("10");
});

describe("those left without a name", () => {
  it("are named when the page is opened, one at a time, from how they began", async () => {
    unnamed("8", { title: "Voice chat, 27 December at 12:05 pm" }, "Tell me about Mars");
    unnamed("9", { title: "Voice chat, 26 December at 9:30 am" }, "Hello.");
    unnamed("10", { title: "Voice chat, 25 December at 9:30 am" });
    b.chat.beginnings["10"] = [said("1", "Tell me about Mars and its moons"), reply("2", "1", "Venus is nearer.")];
    let most = 0;
    let now = 0;
    suggested = async () => {
      most = Math.max(most, ++now);
      await Promise.resolve();
      now--;
      return [];
    };
    await b.enter();
    await b.settle();
    expect(["8", "9", "10"].map(title)).toEqual(["Mars", "Voice chat, 26 December at 9:30 am", "Mars moons"]);
    expect(most).toBe(1);
    expect(b.state.named).toBe(2);
    expect(b.chat.renamed.every(({ ifUnnamed }) => ifUnnamed)).toBe(true);
  });

  it("wait while something is said, and go on after it", async () => {
    unnamed("8", {}, "Tell me about Mars");
    let answers = 0;
    suggested = (_, signal) => answers++ ? Promise.resolve(["Mars"]) : new Promise((_resolve, reject) => { signal!.addEventListener("abort", () => reject(new Error("aborted"))); });
    await b.enter();
    b.desk.readAloud("2");
    await b.settle();
    expect([answers, title("8")]).toEqual([1, "New chat"]);
    const { playbackId } = b.stream.sent.findLast(m => m.kind === "speak")!;
    await b.stream.receive({ kind: "playback_ended", playbackId, reason: "finished", failure: "" });
    await b.settle();
    expect([answers, title("8")]).toEqual([2, "Mars"]);
  });

  it("stay as they are if how they began can't be read", async () => {
    unnamed("8");
    b.chat.beginning = vi.fn(() => Promise.reject(new VoiceChatError("unknown", "unreachable")));
    await b.enter();
    expect(b.chat.beginning).toHaveBeenCalledTimes(1);
    expect([title("8"), b.state.notice]).toEqual(["New chat", undefined]);
    expect(idle.unnamed).toBe(false);
  });
});
