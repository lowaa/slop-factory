import type { Doubt } from "@slop-factory/voice";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { idle, reply, said, VoiceBench } from "../test/voice";
import { heardOut, pass } from "../test/voice_clock";
import { VoiceChatError } from "./voice_chat";

// What a short "cancel" ends, hands-free, and how the page asks when it is unsure.

const brief: Doubt[] = [{ words: "", reason: "brief" }];
const unclear: Doubt[] = [{ words: "Cancel", reason: "unclear" }];
const merge: Doubt[] = [{ words: "234", reason: "critical" }];
const short = ["Cancel.", "Cancel that."];
const works = { working: true, turn: "10" };
const its = [{ chat: "7", turn: "10" }];

let b: VoiceBench;
const sent = () => b.chat.sent.map(({ text }) => text);
const held = () => b.state.held.map(({ text }) => text);

beforeEach(async () => {
  vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout", "performance"] });
  b = new VoiceBench();
  b.renewAfterMs = 3_600_000;
  await b.enter();
  await b.handsFree();
});
afterEach(() => {
  b.desk.leave();
  vi.useRealTimers();
});

// The agent has been at it for a while.
async function working(change = {}) {
  b.chat.update({ ...works, ...change }, [said("10", "Fix it.", "elsewhere")]);
  await pass(b, 3000);
}

async function says(words: string, doubts: Doubt[] = [], levelDb?: number) {
  await b.utters(words, doubts, levelDb);
  await pass(b, 1000);
}

const asks = () => {
  expect(b.chat.cancelled).toEqual([]);
  expect(b.state.doubtfulCancel).toMatchObject({ turn: "10", aloud: true });
  expect(b.announced.at(-1)).toBe("Cancel the turn?");
};

describe.each(short)("%s with the agent at work", words => {
  it("cancels the turn, and says so", async () => {
    await working();
    await says(words);
    expect(b.chat.cancelled).toEqual(its);
    expect(b.state.notice).toBe("The turn was cancelled.");
    expect(b.announced).toEqual(["The turn was cancelled."]);
    expect(sent()).toEqual([]);
  });

  it("says what else was dropped", async () => {
    await working({ queued: ["12", "13"] });
    await says(words);
    expect(b.announced).toEqual(["The turn was cancelled. What was waiting behind it (2) was dropped too."]);
  });

  it("silences what is read meanwhile", async () => {
    await working();
    b.desk.readAloud("2");
    b.sounds();
    await b.utters(words);
    expect(b.state.reading).toBe(false);
    expect(b.chat.cancelled).toEqual(its);
  });

  it("cancels it while its progress is read", async () => {
    await b.utters("Fix it.");
    await working();
    b.chat.update(works, [reply("11", "10", "I am reading the logs.")]);
    b.chat.update(works, [reply("12", "10", "I found the cause.")]);
    await b.stream.receive({ kind: "speech_prepared", playbackId: b.sounds(), speechClass: "milestone", fallback: "" });
    expect(b.state.speaking).toBe(true);
    await b.utters(words);
    expect(b.chat.cancelled).toEqual(its);
    expect(sent()).toEqual(["Fix it."]);
  });

  it("clears nothing that is held", async () => {
    await b.utters("One.", [{ words: "One.", reason: "brief" }]);
    await working();
    await b.finishes(); // that it wasn't sent
    await pass(b, 1500);
    await says(words);
    expect(b.chat.cancelled).toEqual(its);
    expect(held()).toEqual(["One."]);
  });

  it("means no to a question of the page's, and leaves the turn", async () => {
    await working();
    await b.utters("Merge ticket 234.", merge);
    await heardOut(b);
    await says(words);
    expect(b.state).toMatchObject({ question: undefined, notice: "Discarded. Nothing was sent." });
    expect(b.chat.cancelled).toEqual([]);
  });

  it.each([["brief", brief], ["unclear", unclear]] as const)("asks aloud when it is %s", async (_, doubts) => {
    await working();
    await says(words, doubts);
    asks();
  });

  it("asks when the turn had only just begun", async () => {
    b.chat.update(works, [said("10", "Fix it.", "elsewhere")]);
    await says(words);
    asks();
    expect(b.state.doubtfulCancel?.why).toBe("just_began");
  });

  it("asks about that turn, and not what is held, when both may be meant", async () => {
    await b.utters("One.", [{ words: "One.", reason: "brief" }]);
    b.chat.update(works, [said("10", "Fix it.", "elsewhere")]);
    await says(words);
    asks();
    expect(held()).toEqual(["One."]);
  });

  it("asks if the page was saying that itself", async () => {
    b.chat.snapshots[7].messages.push(reply("9", "8", "You can cancel that at any time."));
    b.desk.select("8");
    b.chat.add({ id: "8", title: "Garden" });
    b.desk.select("7");
    await b.settle();
    await working();
    b.desk.readAloud("9");
    b.sounds();
    await b.utters(words);
    asks();
    expect(b.state.doubtfulCancel?.why).toBe("echo");
  });

  it("asks if it may be about what the page says is held", async () => {
    await b.utters("Kitchen.", [{ words: "Kitchen.", reason: "brief" }]);
    b.chat.update(works, [said("10", "Fix it.", "elsewhere")]);
    await pass(b, 4000);
    expect(b.announced).toEqual(["One message wasn’t sent."]);
    b.sounds();
    await b.utters(words);
    asks();
    expect(b.state.doubtfulCancel?.why).toBe("other");
    expect(held()).toEqual(["Kitchen."]);
  });

  it("asks if it may be about a chat that the page looks for", async () => {
    await working();
    b.chat.list = () => new Promise<never>(() => {});
    await b.utters("Open the planning chat.");
    await b.utters(words);
    asks();
  });

  it("asks if it may be about half of a switch", async () => {
    await working();
    await b.utters("Switch to");
    await b.utters(words);
    asks();
  });

  it("never does it for somebody further away", async () => {
    await working();
    await b.utters("Run the tests.", [], -20);
    await says(words, [], -45);
    expect(b.chat.cancelled).toEqual([]);
    expect(b.state.doubtfulCancel).toBeUndefined();
  });

  it("ends the turn that ran as they began, and never the next", async () => {
    await working();
    await b.starts();
    b.chat.update({ working: true, turn: "14" }, [reply("13", "10", "Done.")]);
    await b.ends();
    b.chat.cancels = () => Promise.resolve("not_running");
    await b.written(words);
    expect(b.chat.cancelled).toEqual(its);
    expect(b.announced.at(-1)).toBe("That turn had already ended. Nothing was cancelled.");
  });

  it("cancels nothing once the turn has just ended", async () => {
    await working();
    b.chat.update({ ...idle });
    await says(words);
    expect(b.chat.cancelled).toEqual([]);
    expect(b.state.doubtfulCancel).toBeUndefined();
  });

  it("asks by the button, too, when the turn had only just begun", async () => {
    b.desk.endHandsFree();
    await b.connect();
    b.chat.update(works, [said("10", "Fix it.", "elsewhere")]);
    await b.say(words);
    asks();
    expect(b.state.doubtfulCancel?.why).toBe("just_began");
  });

  it("does the same by the button", async () => {
    b.desk.endHandsFree();
    await b.connect();
    await working();
    await b.say(words);
    expect(b.chat.cancelled).toEqual(its);
    expect(b.announced).toEqual([]);
  });
});

it("only silences a reply at “cancel” once the turn is over", async () => {
  await b.utters("Fix it.");
  await working();
  b.chat.update({ ...idle }, [reply("11", "10", "It is fixed.")]);
  b.sounds();
  await pass(b, 3000);
  expect(b.state.reading).toBe(true);
  await b.utters("Cancel.");
  expect(b.state).toMatchObject({ reading: false, notice: "Nothing was sent." });
  expect(b.chat.cancelled).toEqual([]);
  expect(sent()).toEqual(["Fix it."]);
});

it.each(["Never mind.", "Forget it."])("leaves %s to the agent at work", async words => {
  await working();
  await says(words);
  expect(b.chat.cancelled).toEqual([]);
  expect(sent()).toEqual([words]);
});

describe("asked whether to cancel the turn", () => {
  beforeEach(async () => {
    await working({ queued: ["12"] });
    await b.utters("Cancel.", unclear);
    asks();
    expect(b.isHeard()).toBe(false);
    await heardOut(b);
    await pass(b, 1000);
    expect(b.isHeard()).toBe(true);
  });

  it.each(["Yes.", "Yes, cancel it.", "Yeah, cancel.", "Cancel the turn.", "Go ahead."])("cancels it at %s", async words => {
    await b.utters(words);
    expect(b.chat.cancelled).toEqual(its);
    expect(b.state.doubtfulCancel).toBeUndefined();
    expect(b.announced.at(-1)).toBe("The turn was cancelled. What was waiting behind it (1) was dropped too.");
    expect(sent()).toEqual([]);
  });

  it.each(["No.", "Never mind.", "Stop.", "Don't.", "Don't cancel it.", "No, don’t cancel.", "Do not cancel the turn.", "Don't stop it."])("lets it go on at %s", async words => {
    await b.utters(words);
    expect(b.state).toMatchObject({ doubtfulCancel: undefined, notice: "Nothing was cancelled." });
    expect(b.chat.cancelled).toEqual([]);
    expect(sent()).toEqual([]);
  });

  it("lets it go on at a no, and listens again", async () => {
    await b.utters("No.");
    expect(b.state).toMatchObject({ doubtfulCancel: undefined, notice: "Nothing was cancelled." });
    expect(b.isHeard()).toBe(true);
    await b.utters("Run the tests.");
    expect(sent()).toEqual(["Run the tests."]);
  });

  it.each(["Cancel.", "Cancel that.", "Cancel it.", "Send it.", "Banana."])("asks again at %s, which may mean either", async words => {
    await b.utters(words);
    expect(b.chat.cancelled).toEqual([]);
    expect(b.state.doubtfulCancel).toBeDefined();
    expect(b.announced.at(-1)).toBe("I didn’t catch that. End the agent’s turn? Say “yes” or “keep it going”. What would you like to do?");
  });

  it("takes no unclear or brief yes", async () => {
    await b.utters("Yes.", [{ words: "Yes.", reason: "unclear" }]);
    await heardOut(b);
    await b.utters("Yes.", brief);
    expect(b.chat.cancelled).toEqual([]);
    expect(b.state.doubtfulCancel).toBeDefined();
  });

  it("is answered on screen alone once voice is lost", async () => {
    await b.loses();
    expect(b.state.doubtfulCancel).toMatchObject({ aloud: false });
    await b.desk.cancelTurn(b.state.doubtfulCancel!);
    expect(b.chat.cancelled).toEqual(its);
  });
});

it("takes no yes from the end of its own question", async () => {
  await working();
  await b.utters("Cancel.", unclear);
  await heardOut(b);
  await b.utters("Cancel the turn.");
  expect(b.chat.cancelled).toEqual([]);
  expect(b.state.doubtfulCancel).toBeDefined();
});

it("is answered by the button, too", async () => {
  b.desk.endHandsFree();
  await b.connect();
  await working();
  await b.say("Cancel.", unclear);
  asks();
  await b.say("Yes.");
  expect(b.chat.cancelled).toEqual(its);
});

it("says nothing of it to somebody who taps, and sees it", async () => {
  await working();
  await b.desk.cancelTurn({ chat: { id: "7", title: "Review component" }, turn: "10" });
  expect(b.state.notice).toBe("The turn was cancelled.");
  expect(b.announced).toEqual([]);
});

it("names the chat if the user has left it since", async () => {
  b.chat.add({ id: "8", title: "Garden" });
  await working();
  await b.starts();
  await b.ends();
  b.desk.select("8");
  await b.settle();
  await b.written("Cancel.", unclear);
  expect(b.announced.at(-1)).toBe("In Review component. Cancel the turn?");
});

it("says that it couldn’t tell what became of the turn", async () => {
  await working();
  b.chat.cancels = () => Promise.reject(new VoiceChatError("unknown", "unreachable"));
  await says("Cancel.");
  expect(b.announced.at(-1)).toContain("Couldn’t confirm that the turn was cancelled.");
});
