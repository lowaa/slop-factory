import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { MemoryStore } from "@slop-factory/storage";
import { offered } from "../test/voice_choices";
import { earlier, idle, reply, said, VoiceBench } from "../test/voice";
import { VoiceChatError } from "./voice_chat";

let b: VoiceBench;
beforeEach(() => {
  vi.useFakeTimers();
  b = new VoiceBench();
});
afterEach(() => {
  b.desk.leave();
  vi.useRealTimers();
});

const pass = (ms: number) => vi.advanceTimersByTimeAsync(ms);
const uncertain = () => Promise.reject(new VoiceChatError("unknown", "unreachable"));

async function lose(why?: "limit") {
  await b.loses(why);
  await b.settle();
}

// The chat goes, and is caught up with again.
const away = () => b.chat.give({ kind: "status", status: "reconnecting" });
const live = () => b.chat.give({ kind: "status", status: "live" });

// The connection comes back by itself.
async function back() {
  await pass(500);
  await b.connect();
}

it("looks again for a chat that was missing when asked, and not by itself", async () => {
  b.chat.openFails = new VoiceChatError("refused", "missing");
  await b.enter();
  await pass(60_000);
  expect(b.chat.opened).toEqual(["7"]);
  b.chat.openFails = undefined;
  b.desk.retry();
  expect(b.state.problem).toBeUndefined();
  await b.settle();
  expect(b.state.chat).toEqual(idle);
});

describe("losing Slop Voice", () => {
  it("connects again by itself, with the microphone off until it is asked for", async () => {
    await b.enter();
    await b.handsFree();
    await lose();
    expect(b.microphones).toBe(0);
    expect(b.state).toMatchObject({ voice: "lost", hands: undefined, recovered: false });
    await back();
    expect(b.stream).toMatchObject({ reason: "recovery", mode: "push_to_talk" });
    expect(b.state).toMatchObject({ voice: "open", hands: undefined, talk: "off", recovered: true });
    await pass(120_000);
    expect(b.microphones).toBe(0);
    await b.hold();
    expect(b.microphones).toBe(1);
    expect(b.state.recovered).toBe(false);
  });

  it("sounds when it ends a hands-free conversation, muted or not, and only then", async () => {
    await b.enter();
    await lose();
    expect(b.speakers[0].log.join()).not.toContain("play lost");
    await back();
    await b.handsFree();
    b.desk.mute(true);
    await lose();
    expect(b.speakers[0].log.join()).toContain("play lost");
    expect(b.state.hands).toBeUndefined();
  });

  it("goes on with the speaker that the browser has let sound, and closes it in the end", async () => {
    await b.enter();
    await lose();
    await back();
    expect(b.speakers).toHaveLength(1);
    expect(b.speakers[0].log).not.toContain("close");
    await lose();
    b.desk.leave();
    expect(b.speakers[0].log.filter(entry => entry === "close")).toHaveLength(1);
  });

  it("marks the replies that came meanwhile, and reads one only when asked", async () => {
    await b.enter();
    await b.say("Go.");
    await lose();
    b.chat.update({}, [reply("11", "10", "Done.")]);
    expect(b.state.unspoken).toEqual(["11"]);
    b.desk.readAloud("11");
    expect(b.state.unspoken).toEqual(["11"]);
    await back();
    expect(b.spoken).toEqual([]);
    b.desk.readAloud("11");
    expect(b.spoken).toEqual(["Done."]);
    expect(b.state.unspoken).toEqual([]);
  });

  it("marks a reply that it cut off, and doesn't go on with it", async () => {
    await b.enter();
    await b.say("Go.");
    b.chat.update({}, [reply("11", "10", "Done.")]);
    expect(b.spoken).toEqual(["Done."]);
    await lose();
    expect(b.state).toMatchObject({ unspoken: ["11"], speaking: false });
    await back();
    expect(b.spoken).toEqual([]);
  });

  it.each([["goes", undefined], ["is full", "limit"]] as const)("marks a reply that was waiting for the user to finish talking, as it %s", async (_, why) => {
    await b.enter();
    await b.say("Go.");
    await b.hold();
    b.chat.update({}, [reply("11", "10", "Done.")]);
    await lose(why);
    expect(b.state).toMatchObject({ talk: "off", unspoken: ["11"], speaking: false, notice: "Couldn’t read the reply aloud. It’s on screen." });
  });

  it("doesn't mark a reply that quiet hours keep back", async () => {
    await b.enter();
    await b.say("Go.");
    await b.say("And then?");
    b.settings.change("7", { quietHours: "00:00-23:59" });
    b.chat.give({ kind: "status", status: "reconnecting" });
    b.chat.update({ working: true, turn: "11" }, [reply("12", "10", "Done.")]);
    b.chat.give({ kind: "status", status: "live" });
    await lose();
    b.chat.update({}, [reply("13", "11", "That too.")]);
    expect(b.state).toMatchObject({ unspoken: [], notice: undefined });
  });

  it("doesn't mark a reply that the user silenced", async () => {
    await b.enter();
    await b.say("Go.");
    b.chat.update({}, [reply("11", "10", "Done.")]);
    b.desk.stopSpeaking();
    expect(b.state.unspoken).toEqual([]);
  });

  it("reads aloud what comes once it is back, and touches no turn", async () => {
    await b.enter();
    await b.say("Go.");
    b.chat.update({ working: true, turn: "10" });
    await lose();
    await back();
    b.chat.update({}, [reply("11", "10", "Done.")]);
    expect(b.spoken).toEqual(["Done."]);
    expect(b.chat.cancelled).toEqual([]);
    expect(b.chat.sent).toHaveLength(1);
  });

  it("doesn't wait for a service that the conversation has no use for", async () => {
    b.choices = offered();
    b.settings.change("7", { synthesis: "cloud-voice" });
    await b.enter();
    b.readiness = { status: "not_ready", components: [{ kind: "synthesis", state: "failed", reason: "" }] };
    await lose();
    await back();
    expect(b.stream.reason).toBe("recovery");
    expect(b.state.voice).toBe("open");
  });

  it("keeps trying where Slop Voice has no room, and stops saying so then", async () => {
    await b.enter();
    await lose();
    await pass(500);
    await lose("limit");
    expect(b.state.notice).toContain("as much as it allows");
    expect(b.transport.streams).toHaveLength(2);
    await pass(2_000);
    expect(b.transport.streams).toHaveLength(2);
    await pass(3_000);
    await b.connect();
    expect(b.state).toMatchObject({ voice: "open", notice: undefined });
  });
});

describe("typing instead", () => {
  it("is offered once voice can't be used, and sends by the same rules", async () => {
    await b.enter();
    expect(b.state.draft).toBeUndefined();
    b.readiness = { status: "unreachable" };
    b.chat.update({ working: true, turn: "2" });
    await lose();
    expect(b.state.draft).toBe("");
    b.desk.type("  ");
    b.desk.sendTyped();
    b.desk.type("Go on. ");
    b.desk.sendTyped();
    await b.settle();
    expect(b.chat.sent).toMatchObject([{ chat: "7", text: "Go on.", action: "queue", turn: "2" }]);
    expect(b.state.draft).toBe("");
  });

  it("is offered from the start where voice isn't ready", async () => {
    b.readiness = { status: "not_ready", components: [] };
    b.desk.enter(b.page);
    b.desk.select("7");
    await b.settle();
    expect(b.state.draft).toBe("");
    expect(b.transport.streams).toHaveLength(0);
  });

  it("is offered while a service still needs the user's consent", async () => {
    b.choices = offered();
    b.settings.change("7", { transcription: "cloud-ears" });
    await b.enter();
    expect(b.state.draft).toBe("");
  });

  it.each(["denied", "missing", "busy"] as const)("is offered when the microphone is %s, whether or not voice is ready", async problem => {
    await b.enter();
    b.microphoneFails = problem;
    b.desk.press();
    await b.settle();
    expect(b.state).toMatchObject({ voice: "open", talk: "off", draft: "" });
    b.microphoneFails = undefined;
    await b.say("Go.");
    expect(b.state.draft).toBeUndefined();
  });

  it("is offered once the microphone is refused hands-free, which isn't asked for again", async () => {
    await b.enter();
    b.microphoneFails = "denied";
    b.desk.startHandsFree();
    await b.connect();
    expect(b.state).toMatchObject({ hands: undefined, talk: "off", draft: "" });
    expect(b.microphonesAsked).toBe(1);
  });

  it("is never cleared or sent for the user, and goes when they talk again", async () => {
    await b.enter();
    await lose();
    b.desk.type("Half a tho");
    await back();
    await b.say("Hello.");
    expect(b.state.draft).toBe("Half a tho");
    expect(b.chat.sent.map(p => p.text)).toEqual(["Hello."]);
    b.desk.type("");
    await b.hold();
    expect(b.state.draft).toBe("");
    b.desk.release();
    expect(b.state.draft).toBeUndefined();
  });

  it("stays with its own chat", async () => {
    b.chat.add({ id: "8", title: "Another" });
    await b.enter();
    await lose();
    b.desk.type("For seven.");
    b.desk.select("8");
    await b.settle();
    expect(b.state.draft).toBe("");
    b.desk.select("7");
    expect(b.state.draft).toBe("For seven.");
  });

  it("isn't sent to a chat that is out of reach", async () => {
    await b.enter();
    await lose();
    b.chat.give({ kind: "status", status: "reconnecting" });
    b.desk.type("Wait.");
    b.desk.sendTyped();
    await b.settle();
    expect(b.chat.sent).toEqual([]);
    expect(b.state.draft).toBe("Wait.");
  });

  it("isn't taken for a command to the page", async () => {
    await b.enter();
    await lose();
    b.desk.type("New chat");
    b.desk.sendTyped();
    await b.settle();
    expect(b.chat.sent).toMatchObject([{ text: "New chat" }]);
    expect(b.chat.created).toEqual([]);
  });
});

describe("losing the chat alone", () => {
  it("changes nothing for a moment", async () => {
    await b.enter();
    await b.handsFree();
    away();
    await pass(9_999);
    live();
    await pass(5_000);
    expect(b.microphones).toBe(1);
    expect(b.state).toMatchObject({ cutOff: false, recovered: false });
  });

  it("turns the microphone off after that, for good", async () => {
    await b.enter();
    await b.handsFree();
    away();
    // Each attempt says so again, which doesn't start the wait over.
    await pass(6_000);
    b.chat.give({ kind: "status", status: "offline" });
    await pass(4_000);
    expect(b.microphones).toBe(0);
    expect(b.state).toMatchObject({ cutOff: true, hands: undefined });
    expect(b.speakers[0].log.join()).toContain("play lost");
    await b.connect();
    b.desk.press();
    b.desk.startHandsFree();
    await b.settle();
    expect(b.microphones).toBe(0);
    live();
    await pass(5_000);
    expect(b.microphones).toBe(0);
    expect(b.state).toMatchObject({ cutOff: false, recovered: true });
    await b.hold();
    expect(b.microphones).toBe(1);
  });

  it("marks the replies it catches up on, and doesn't read them out late", async () => {
    await b.enter();
    await b.say("Go.");
    away();
    b.chat.update({}, [reply("11", "10", "Done.")]);
    live();
    expect(b.state).toMatchObject({ voice: "open", unspoken: ["11"] });
    expect(b.spoken).toEqual([]);
  });

  it("drops what the button was held for", async () => {
    await b.enter();
    await b.hold();
    away();
    await pass(10_000);
    expect(b.microphones).toBe(0);
    expect(b.state.notice).toContain("Nothing of it was sent");
    b.desk.release();
    await b.settle();
    expect(b.chat.sent).toEqual([]);
  });

  it("is forgotten in another chat", async () => {
    b.chat.add({ id: "8", title: "Another" });
    await b.enter();
    away();
    b.desk.select("8");
    await b.settle();
    live();
    await pass(10_000);
    expect(b.state.cutOff).toBe(false);
  });

  it("doesn't tell another chat that it is connected again", async () => {
    b.chat.add({ id: "8", title: "Another" });
    await b.enter();
    away();
    await pass(10_000);
    expect(b.state.cutOff).toBe(true);
    b.desk.select("8");
    expect(b.state).toMatchObject({ cutOff: false, recovered: false });
  });

  it("opens a chat by itself that couldn't be, once", async () => {
    b.chat.openFails = new VoiceChatError("unknown", "unreachable");
    await b.enter();
    expect(b.state.problem).toBe("unreachable");
    await pass(500);
    expect(b.chat.opened).toHaveLength(2);
    b.chat.openFails = undefined;
    globalThis.dispatchEvent(new Event("focus"));
    globalThis.dispatchEvent(new Event("online"));
    await pass(60_000);
    expect(b.state).toMatchObject({ problem: undefined, chat: idle });
    expect(b.chat.followed).toEqual(["7"]);
  });

  it("doesn't try again for a chat that is gone", async () => {
    b.chat.openFails = new VoiceChatError("refused", "missing");
    await b.enter();
    await pass(60_000);
    expect(b.chat.opened).toHaveLength(1);
  });
});

describe("a page that was reloaded", () => {
  let storage: MemoryStore;
  const kept = () => storage.get("slop-bot-voice-sending");

  // The first page sends something and never hears of it.
  async function reload() {
    storage = new MemoryStore();
    b = new VoiceBench(storage);
    b.chat.answers = [uncertain];
    await b.enter();
    await b.say("My secret plan.");
    const { requestId } = b.chat.sent[0];
    expect(JSON.parse(kept()!)).toEqual([{ chat: "7", requestId, cursor: "2" }]);
    b.desk.leave();
    b = new VoiceBench(storage);
    return requestId;
  }

  it("asks nothing when the chat has the prompt", async () => {
    const requestId = await reload();
    b.chat.snapshots["7"] = { chat: idle, messages: [...earlier, said("10", "My secret plan.", requestId)], cursor: "10" };
    await b.enter();
    expect(b.state.unsure).toBe(false);
    expect(b.chat.followed).toEqual(["7"]);
    expect(kept()).toBeNull();
  });

  it("looks as far back as the prompt was sent", async () => {
    const requestId = await reload();
    b.chat.snapshots["7"] = { chat: idle, messages: [reply("90", "10", "Much later.")], cursor: "90" };
    await b.enter();
    const search = b.chat.listeners[1];
    expect(search).toMatchObject({ chat: "7", cursor: "2" });
    search.listen({ kind: "update", chat: idle, messages: [said("10", "My secret plan.", requestId)], cursor: "10" });
    search.listen({ kind: "status", status: "live" });
    expect(b.state).toMatchObject({ unsure: false, messages: [{ id: "90" }] });
    expect(b.chat.followed).toEqual(["7"]);
    expect(kept()).toBeNull();
  });

  it("says so when it isn't there, until it is or the user has looked", async () => {
    const requestId = await reload();
    await b.enter();
    b.chat.listeners[1].listen({ kind: "status", status: "live" });
    expect(b.state.unsure).toBe(true);
    expect(b.chat.sent).toEqual([]);
    b.chat.update({}, [said("10", "My secret plan.", requestId)]);
    expect(b.state.unsure).toBe(false);
    expect(kept()).toBeNull();

    await reload();
    await b.enter();
    b.chat.listeners[1].listen({ kind: "status", status: "live" });
    b.desk.settleUnsure();
    expect(b.state.unsure).toBe(false);
    expect(kept()).toBeNull();
  });

  it("stops looking when it goes to another chat", async () => {
    await reload();
    b.chat.add({ id: "8", title: "Another" });
    await b.enter();
    b.desk.select("8");
    await b.settle();
    expect(b.chat.followed).toEqual(["8"]);
    expect(b.state.unsure).toBe(false);
  });

  it.each([
    ["was accepted", () => Promise.resolve({ message: "10" })],
    ["was refused", () => Promise.reject(new VoiceChatError("refused", "busy"))],
  ])("has nothing to look for when the prompt %s", async (_, answer) => {
    storage = new MemoryStore();
    b = new VoiceBench(storage);
    b.chat.answers = [answer];
    await b.enter();
    await b.say("Go.");
    expect(kept()).toBeNull();
  });
});
