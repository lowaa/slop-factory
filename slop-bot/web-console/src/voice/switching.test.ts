import type { Doubt } from "@slop-factory/voice";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { idle, reply, said, VoiceBench } from "../test/voice";
import { heardOut } from "../test/voice_clock";
import { VoiceChatError, type ChatState } from "./voice_chat";

let b: VoiceBench;
beforeEach(() => {
  b = new VoiceBench();
  b.chat.add({ id: "8", title: "Slop Voice planning" });
  b.chat.add({ id: "9", title: "Slop Factory review", scope: { kind: "repository", target: "slop-factory" } });
});
afterEach(() => { b.desk.leave(); });

const ticket234 = { ...idle, id: "12", title: "Ticket #234", scope: { kind: "ticket", target: "234" } };
const critical = (words: string) => [{ words, reason: "critical" as const }];
const unclear = (words: string) => [{ words, reason: "unclear" as const }];
const unconfirmed = () => Promise.reject(new VoiceChatError("unknown", "unreachable"));

// askWhileHeld has something asked about while the button is held again.
async function askWhileHeld() {
  await b.enter();
  await b.hold();
  b.desk.release();
  await b.hold();
  await b.written("Merge ticket 230", critical("230"));
}

function answerOnScreen() {
  const { key, text } = b.state.question!;
  b.desk.answer(key, text);
}

function hanging<T>() {
  let finish!: (value: T) => void;
  const promise = new Promise<T>(resolve => { finish = resolve; });
  return { wait: () => promise, finish };
}

// The user says something in doubt and, in one go, a cancel that is in doubt too.
async function saysBoth(first: string, doubts: Doubt[]) {
  await b.enter();
  b.chat.update({ working: true, turn: "12" });
  await b.handsFree();
  await b.starts();
  await b.ends();
  await b.goesOn();
  await b.written(first, doubts);
  await b.ends();
  await b.written("Cancel the turn.", unclear("Cancel"));
}

// The same with the button, and they answer the first before the words of the
// second are there.
async function answersBefore(answer: string) {
  await b.enter();
  b.chat.update({ working: true, turn: "12" });
  await b.hold();
  b.desk.release();
  await b.hold();
  b.desk.release();
  await b.written("Merge ticket 7", critical("7"));
  await b.hold();
  await b.written("Cancel the turn.", unclear("Cancel"));
  expect(b.state.question).toBeUndefined();
  b.desk.release();
  await b.written(answer);
  expect(b.state.doubtfulCancel).toBeDefined();
}

describe("switching by voice", () => {
  it("goes to the one that goes by the name, says so, and sends nothing", async () => {
    await b.enter();
    expect(b.announced).toEqual([]);
    await b.say("Switch to the slop voice chat.");
    expect(b.shown).toEqual(["8"]);
    expect(b.state).toMatchObject({ chat: { id: "8" }, announcement: "Now in Slop Voice planning." });
    expect(b.announced).toEqual(["Now in Slop Voice planning."]);
    expect(b.chat.sent).toEqual([]);
    expect(b.chat.followed).toEqual(["8"]);
    await b.say("Go back to the last chat");
    expect(b.shown).toEqual(["8", "7"]);
    expect(b.announced.at(-1)).toBe("Now in Review component, for ticket 7, Fix the sweep.");
  });

  it("asks which of several, and takes a place or a name for an answer", async () => {
    await b.enter();
    await b.say("Open the slop chat");
    expect(b.shown).toEqual([]);
    expect(b.state.command?.ask).toMatchObject({ kind: "which", choices: [{ id: "8" }, { id: "9" }], more: false });
    expect(b.announced).toEqual(["Which one? First, Slop Voice planning. Second, Slop Factory review."]);
    await b.say("The second one.");
    expect(b.shown).toEqual(["9"]);
    await b.say("Switch to the slop chat");
    expect(b.shown).toEqual(["9", "8"]);
    await b.say("Which chat is this?");
    expect(b.announced.at(-1)).toBe("This is Slop Voice planning.");
    b.chat.add({ id: "10", title: "Slop Voice billing" });
    b.desk.select("7");
    await b.settle();
    await b.say("Open the slop voice chat");
    await b.say("Billing.");
    expect(b.shown.at(-1)).toBe("10");
  });

  describe("to another, without saying which", () => {
    const wordings = ["Switch to another chat.", "Switch to a different chat.", "Go to some other chat", "Take me to one of my other chats.", "Switch to the other chat"];

    it.each(wordings)("asks which of several: %s", async words => {
      await b.enter();
      await b.say(words);
      expect(b.shown).toEqual([]);
      expect(b.state.command?.ask).toMatchObject({ kind: "which", choices: [{ id: "8" }, { id: "9" }], more: false });
      expect(b.announced).toEqual(["Which one? First, Slop Voice planning. Second, Slop Factory review."]);
      await b.say("The second one.");
      expect(b.shown).toEqual(["9"]);
      expect(b.chat.sent).toEqual([]);
    });

    it.each(wordings)("offers the only other one: %s", async words => {
      b.chat.recent = b.chat.recent.filter(({ id }) => id !== "9");
      await b.enter();
      await b.say(words);
      expect(b.shown).toEqual([]);
      expect(b.announced).toEqual(["Switch to Slop Voice planning?"]);
      await b.say("Yes.");
      expect(b.shown).toEqual(["8"]);
      expect(b.chat.sent).toEqual([]);
    });

    it.each(wordings)("stays, and sends nothing, at a “cancel” while it asks: %s", async words => {
      await b.enter();
      await b.say(words);
      await b.say("Cancel.");
      expect(b.state.command).toBeUndefined();
      expect(b.shown).toEqual([]);
      expect(b.chat.sent).toEqual([]);
    });

    it.each([
      ["Another", "Switch to another chat."], ["Other", "Switch to the other chat."], ["Different", "Switch to a different chat."],
    ])("goes to one that is called %s", async (title, words) => {
      b.chat.add({ id: "10", title });
      b.chat.add({ id: "11", title: `${title} planets` });
      await b.enter();
      await b.say(words);
      expect(b.shown).toEqual(["10"]);
      await b.say(words); // from there, it is one of the rest
      expect(b.state.command?.ask).toMatchObject({ kind: "which", choices: [{ id: "7" }, { id: "8" }, { id: "9" }], more: true });
    });

    it("asks about a name like that if it may have been misheard", async () => {
      b.chat.add({ id: "10", title: "Another" });
      await b.enter();
      await b.say("Switch to another chat.", unclear("another"));
      expect(b.shown).toEqual([]);
      await b.say("Yes.");
      expect(b.shown).toEqual(["10"]);
    });

    it("says so if there is none", async () => {
      b.chat.recent = b.chat.recent.filter(({ id }) => id === "7");
      await b.enter();
      await b.say("Switch to another chat.");
      expect(b.announced).toEqual(["There is no other conversation to go to."]);
      expect(b.state.command).toBeUndefined();
    });
  });

  it("never guesses at a name that nothing has", async () => {
    await b.enter();
    await b.say("Open the slop voice accounts chat");
    expect(b.shown).toEqual([]);
    expect(b.state.command?.ask).toMatchObject({ kind: "near", choices: [{ id: "8" }] });
    expect(b.announced).toEqual(["No conversation is called slop voice accounts. Did you mean Slop Voice planning?"]);
    await b.say("No.");
    expect(b.state.command).toBeUndefined();
    await b.say("Open the invoices chat");
    await b.say("Send it as a message.");
    expect(b.chat.sent).toMatchObject([{ chat: "7", text: "Open the invoices chat" }]);
  });

  it("goes by a chat's name said without “chat”, or asks about a near one", async () => {
    await b.enter();
    await b.say("Switch to the slop voice planning.");
    expect(b.shown).toEqual(["8"]);
    await b.say("Take me to the slop factory reviews");
    expect(b.announced.at(-1)).toBe("No conversation is called slop factory reviews. Did you mean Slop Factory review?");
    await b.say("Yes.");
    expect(b.shown).toEqual(["8", "9"]);
    await b.say("Open the slop voice planning");
    expect(b.shown).toEqual(["8", "9", "8"]);
    expect(b.chat.sent).toEqual([]);
  });

  it("says so when the near name said without “chat” is this chat's", async () => {
    await b.enter();
    await b.say("Switch to the review componant");
    expect(b.state.announcement).toBe("You’re already in Review component, for ticket 7.");
    expect(b.chat.sent).toEqual([]);
  });

  it("leaves what was said without “chat” to the agent if no chat is called anything like it", async () => {
    await b.enter();
    await b.say("Switch to the new API.");
    await b.say("Open the slop voice");
    expect(b.shown).toEqual([]);
    expect(b.state.command).toBeUndefined();
    expect(b.chat.sent.map(({ chat, text }) => [chat, text])).toEqual([["7", "Switch to the new API."], ["7", "Open the slop voice"]]);
  });

  it("asks about a chat's name said without “chat” that may have been misheard", async () => {
    await b.enter();
    await b.say("Switch to the slop voice planning", unclear("planning"));
    expect(b.shown).toEqual([]);
    expect(b.state.command?.ask).toMatchObject({ kind: "confirm", command: { do: "switch", to: { kind: "name", name: "slop voice planning" } } });
    await b.say("Yes.");
    expect(b.shown).toEqual(["8"]);
    expect(b.chat.sent).toEqual([]);
  });

  it("finds a ticket's chat, says when there is no such ticket, and offers one for a ticket without", async () => {
    b.tickets["234"] = "Fix the login page";
    b.tickets["240"] = "Personalise speech";
    b.chat.scoped["234"] = [ticket234];
    b.chat.snapshots["12"] = { chat: ticket234, messages: [], cursor: "0" };
    await b.enter();
    await b.say("Switch to the chat for ticket 230.");
    expect(b.state.announcement).toBe("There is no ticket 230.");
    await b.say("Switch to the chat for ticket 234.");
    expect(b.announced.at(-1)).toBe("Now in Ticket #234, Fix the login page.");
    await b.say("Switch to the chat for ticket 240.");
    expect(b.announced.at(-1)).toBe("There is no conversation for ticket 240 yet. Start one?");
    expect(b.chat.created).toEqual([]);
    await b.say("Yes.");
    expect(b.chat.created).toMatchObject([{ title: "Ticket #240", scope: { kind: "ticket", target: "240" } }]);
    expect(b.state.announcement).toBe("New conversation: Ticket #240, Personalise speech.");
  });

  it("asks about a number that may have been misheard, and about its correction too", async () => {
    b.tickets["234"] = "Fix the login page";
    b.chat.scoped["234"] = [ticket234];
    b.chat.snapshots["12"] = { chat: ticket234, messages: [], cursor: "0" };
    await b.enter();
    await b.say("Switch to the chat for ticket 230.", unclear("230"));
    expect(b.announced).toEqual(["Switch to the conversation for ticket 230? There is no ticket 230."]);
    await b.say("No, 234.");
    expect(b.shown).toEqual([]);
    expect(b.announced.at(-1)).toBe("Switch to the conversation for ticket 234? Ticket 234 is Fix the login page.");
    await b.say("Yes.");
    expect(b.shown).toEqual(["12"]);
  });

  it.each([
    ["of a ticket with no chat", "Open the chat for ticket 47.", [], { do: "switch", to: { kind: "ticket", id: "48" } }],
    ["for a new chat", "New chat for ticket 47.", critical("47"), { do: "create", for: { kind: "ticket", id: "48" } }],
  ] as const)("asks about another number %s", async (_, words, doubts, command) => {
    b.tickets[47] = "Tidy the footer";
    await b.enter();
    await b.say(words, [...doubts]);
    await b.say("48");
    expect(b.state.command).toMatchObject({ ask: { kind: "confirm", command, doubts: [{ words: "48", reason: "corrected" }] } });
    expect([b.shown, b.chat.created]).toEqual([[], []]);
  });

  it("takes no number for an answer about a name", async () => {
    await b.enter();
    await b.say("Switch to the slop voice chat.", unclear("voice"));
    const { command } = b.state;
    await b.say("48");
    expect(b.state.command).toBe(command);
    expect(b.state.notice).toContain("That sounded like “48”.");
  });

  it("looks through every page of what was used lately", async () => {
    await b.enter();
    b.chat.list = query => Promise.resolve(query.page ? { chats: [b.chat.recent[1]] } : { chats: [idle], next: "2" });
    await b.say("Switch to the slop voice chat.");
    expect(b.shown).toEqual(["8"]);
  });

  it("shows the list, and says when there is nowhere to go back to", async () => {
    await b.enter();
    await b.say("Switch chat.");
    expect(b.shown).toEqual(["list"]);
    await b.say("Go back to the last chat.");
    expect(b.state.announcement).toBe("There is no earlier conversation to go back to.");
    await b.say("Switch to the review component chat");
    expect(b.state.announcement).toBe("You’re already in Review component, for ticket 7.");
  });

  it("does nothing with a finding that comes after the user has gone elsewhere", async () => {
    await b.enter();
    const list = hanging<{ chats: ChatState[] }>();
    b.chat.list = list.wait;
    await b.say("Switch to the slop voice chat.");
    expect(b.state.seeking).toBe(true);
    b.desk.select("9");
    await b.settle();
    list.finish({ chats: b.chat.recent });
    await b.settle();
    expect(b.shown).toEqual([]);
    expect(b.state).toMatchObject({ seeking: false, chat: { id: "9" } });
  });

  it("says nothing of a search that fails after another was begun, and goes on with that", async () => {
    await b.enter();
    let fail!: (reason: Error) => void;
    const next = hanging<{ chats: ChatState[] }>();
    const lists = [() => new Promise<{ chats: ChatState[] }>((_, reject) => { fail = reject; }), next.wait];
    b.chat.list = () => lists.shift()!();
    await b.say("Switch to the slop voice chat.");
    await b.say("Switch to the slop factory chat.");
    fail(new VoiceChatError("unknown", "unreachable"));
    await b.settle();
    expect(b.state).toMatchObject({ seeking: true, announcement: undefined });
    next.finish({ chats: b.chat.recent });
    await b.settle();
    expect(b.shown).toEqual(["9"]);
  });

  it("does nothing at a tap on what was asked before", async () => {
    await b.enter();
    await b.say("Open the slop chat.");
    const { key } = b.state.command!;
    b.desk.dropCommand(key);
    b.tickets[47] = "Tidy the footer";
    await b.say("Open the chat for ticket 47.");
    const { command } = b.state;
    expect(command).toMatchObject({ ask: { kind: "none" } });
    b.desk.acceptCommand(key);
    b.desk.pickChat(key, "9");
    b.desk.dropCommand(key);
    b.desk.sendCommandAsMessage(key);
    await b.settle();
    expect(b.state.command).toBe(command);
    expect([b.shown, b.chat.sent, b.chat.created]).toEqual([[], [], []]);
  });

  it("ignores a command said to a chat that was left before it was written down", async () => {
    await b.enter();
    await b.hold();
    b.desk.release();
    b.desk.select("9");
    await b.settle();
    await b.written("New chat.");
    expect(b.chat.created).toEqual([]);
    expect(b.state.notice).toContain("nothing was done");
  });

  it("says when the daemon can't be asked", async () => {
    await b.enter();
    b.chat.list = () => Promise.reject(new VoiceChatError("unknown", "unreachable"));
    await b.say("Switch to the slop voice chat.");
    expect(b.state.announcement).toContain("didn’t answer");
  });
});

const add = (id: string, title: string) => { b.chat.add({ id, title }); };
const brief = (words: string) => [{ words, reason: "brief" as const }];
const held = () => b.state.held.map(({ text }) => text);

describe("a name that sounds like another word", () => {
  it.each(["Switch to the T chat.", "Switch to the T-chat.", "Switch to T.", "Switch to the tee chat."])("is asked about: %s", async words => {
    add("10", "Tea");
    await b.enter();
    await b.say(words);
    expect(b.shown).toEqual([]);
    expect(b.announced).toEqual([`No conversation is called ${words.includes("tee") ? "tee" : "T"}. Did you mean Tea?`]);
    await b.say("Yes.");
    expect(b.shown).toEqual(["10"]);
    expect(b.chat.sent).toEqual([]);
  });

  it.each(["Switch to the T chat.", "Switch to the T-chat.", "Switch to T."])("is answered when no chat has it: %s", async words => {
    await b.enter();
    await b.say(words);
    expect(b.announced).toEqual(["No conversation is called T."]);
    expect(b.chat.sent).toEqual([]);
  });

  it("never goes to one of two that sound the same without asking", async () => {
    add("10", "Tea");
    add("11", "Tee");
    await b.enter();
    await b.say("Switch to the tea chat.");
    expect(b.shown).toEqual([]);
    expect(b.announced).toEqual(["Which one? First, Tea. Second, Tee."]);
    await b.say("Tea.");
    expect(b.shown).toEqual([]);
    await b.say("The second one.");
    expect(b.shown).toEqual(["11"]);
    // Said here, it may be this one or the other.
    await b.say("Switch to the tee chat.");
    expect(b.shown).toEqual(["11"]);
    expect(b.announced.at(-1)).toBe("Switch to the conversation called Tea?");
    await b.say("Yes.");
    expect(b.shown).toEqual(["11", "10"]);
  });

  it.each(["Tea", "T", "Four", "A"])("can be given to a chat, and is found again: %s", async title => {
    await b.enter();
    await b.say(`Call this chat ${title}.`);
    expect(b.chat.renamed).toEqual([{ chat: "7", title }]);
    expect(b.announced).toEqual([`This chat is now called ${title}.`]);
    expect(await b.desk.rename({ id: "8", title: "Slop Voice planning" }, title)).toBeUndefined();
    b.desk.select("9");
    await b.settle();
    await b.say(`Switch to the ${title} chat.`);
    expect(b.state.command?.ask).toMatchObject({ kind: "which", choices: [{ title }, { title }] });
  });

  describe("said alone, hands-free, and too short to be sure of", () => {
    beforeEach(async () => {
      add("10", "Tea");
      await b.enter();
      await b.handsFree();
    });

    it.each(["T.", "Tea."])("is asked about: %s", async words => {
      await b.utters(words, brief(words));
      expect(b.announced).toEqual(["Switch to the conversation called Tea?"]);
      expect(held()).toEqual([]);
      b.desk.acceptCommand(b.state.command!.key);
      await b.settle();
      expect(b.shown).toEqual(["10"]);
      expect(b.chat.sent).toEqual([]);
    });

    it("is asked about when several have it", async () => {
      add("11", "Tee");
      await b.utters("T.", brief("T."));
      expect(b.announced).toEqual(["Which one? First, Tea. Second, Tee."]);
    });

    it("is held if no other chat is called that, or nobody can tell", async () => {
      await b.utters("Mm.", brief("Mm."));
      await b.utters("Review component.", brief("Review component."));
      b.chat.list = () => Promise.reject(new VoiceChatError("unknown", "unreachable"));
      await b.utters("T.", brief("T."));
      expect(held()).toEqual(["Mm.", "Review component.", "T."]);
      expect(b.announced).toEqual([]);
    });

    it("isn't asked about once something was asked of the agent", async () => {
      const list = hanging<{ chats: ChatState[] }>();
      b.chat.list = list.wait;
      await b.utters("T.", brief("T."));
      await b.utters("Run the tests.");
      list.finish({ chats: b.chat.recent });
      await b.settle();
      expect(b.state.command).toBeUndefined();
      expect(held()).toEqual(["T."]);
      expect(b.chat.sent).toMatchObject([{ text: "Run the tests." }]);
    });

    it("doesn't take the place of a switch that was asked for meanwhile", async () => {
      const list = hanging<{ chats: ChatState[] }>();
      const { chat: { recent } } = b;
      b.chat.list = list.wait;
      await b.utters("T.", brief("T."));
      b.chat.list = () => Promise.resolve({ chats: recent });
      await b.utters("Open the slop chat.");
      list.finish({ chats: recent });
      await b.settle();
      expect(b.state.command?.ask).toMatchObject({ kind: "which", name: "slop" });
      expect(held()).toEqual(["T."]);
    });
  });
});

describe("a new conversation", () => {
  it("is like the one it is made from, by voice or by a tap", async () => {
    await b.enter();
    await b.say("New chat called Release Planning.");
    expect(b.chat.created).toMatchObject([{ title: "Release Planning", scope: { kind: "global" }, settings: idle.settings }]);
    expect(b.state).toMatchObject({ chat: { id: "20" }, announcement: "New conversation: Release Planning." });
    b.desk.createChat();
    await b.settle();
    expect(b.chat.created[1].title).toBe("New chat");
    expect(b.shown).toEqual(["20", "21"]);
    await b.say("New chat in the slop factory repo");
    expect(b.chat.created[2]).toMatchObject({ title: "slop-factory", scope: { kind: "repository", target: "slop-factory" } });
    await b.say("New chat in the billing repo");
    expect(b.chat.created).toHaveLength(3);
    expect(b.state.announcement).toBe("There is no repository called billing.");
  });

  it("is asked for again with the same ID when nobody knows if it was made", async () => {
    await b.enter();
    b.chat.creations = [unconfirmed];
    await b.say("New chat.");
    const { key, ask: asked, aloud } = b.state.command!;
    expect([asked.kind, aloud]).toEqual(["unconfirmed", false]);
    expect(b.shown).toEqual([]);
    b.desk.acceptCommand(key);
    await b.settle();
    expect(b.chat.created).toHaveLength(2);
    expect(b.chat.created[1]).toEqual(b.chat.created[0]);
    expect(b.shown).toHaveLength(1);
  });

  it("isn't made for a ticket that doesn't exist, nor with settings that no longer work", async () => {
    await b.enter();
    b.chat.creations = [() => Promise.reject(new VoiceChatError("refused", "missing")), () => Promise.reject(new VoiceChatError("refused", "changed"))];
    await b.say("New chat for ticket 230");
    expect(b.state.announcement).toBe("There is no ticket 230. Nothing was made.");
    await b.say("New chat");
    expect(b.state.announcement).toContain("settings can’t be used");
    expect(b.shown).toEqual([]);
  });

  it("doesn't pull back a user who has gone elsewhere meanwhile", async () => {
    await b.enter();
    const made = hanging<ChatState>();
    b.chat.creations = [made.wait];
    await b.say("New chat called Later");
    b.desk.select("9");
    await b.settle();
    made.finish({ ...idle, id: "30", title: "Later" });
    await b.settle();
    expect(b.shown).toEqual([]);
    expect(b.state.announcement).toContain("Later was made");
  });

  it("isn't asked about when it fails after the user has gone elsewhere", async () => {
    await b.enter();
    let fail!: (reason: Error) => void;
    b.chat.creations = [() => new Promise((_, reject) => { fail = reject; })];
    b.desk.createChat();
    await b.settle();
    b.desk.select("8");
    await b.settle();
    fail(new VoiceChatError("unknown", "unreachable"));
    await b.settle();
    expect(b.state.command).toBeUndefined();
    expect(b.state.announcement).toBe("Now in Slop Voice planning.");
  });
});

const change = () => b.say("Change the name back.");

describe("renaming", () => {
  it("gives the chat the name, says it back, and finds it by that name at once", async () => {
    await b.enter();
    await b.say("Call this chat Mars.", unclear("Mars"));
    expect(b.chat.renamed).toEqual([{ chat: "7", title: "Mars" }]);
    expect(b.announced).toEqual(["This chat is now called Mars."]);
    expect(b.state).toMatchObject({ chat: { id: "7", title: "Mars" }, announcement: "This chat is now called Mars." });
    await b.say("Switch to the voice planning chat");
    await b.say("Switch to the Mars chat.");
    expect(b.shown).toEqual(["8", "7"]);
    expect(b.chat.sent).toEqual([]);
  });

  it("allows a name that another has, and says so", async () => {
    await b.enter();
    await b.say("Rename this chat to slop voice planning");
    expect(b.state.chat?.title).toBe("Slop voice planning");
    expect(b.announced).toEqual(["This chat is now called Slop voice planning. Another conversation is called that too."]);
  });

  it("changes nothing for the name it has", async () => {
    await b.enter();
    await b.say("Call this chat Review component");
    expect(b.chat.renamed).toEqual([]);
    expect(b.announced).toEqual(["This chat is already called Review component."]);
  });

  it("puts the old name back", async () => {
    await b.enter();
    await b.say("Call this chat Mars");
    await change();
    expect(b.chat.renamed.at(-1)).toEqual({ chat: "7", title: "Review component" });
    expect(b.announced.at(-1)).toBe("This chat is now called Review component.");
    expect(b.chat.sent).toEqual([]);
  });

  it("leaves “the name” to the agent if it isn't clearly the chat's", async () => {
    await b.enter();
    await change();
    await b.say("Call this chat Mars");
    await b.say("Rename the function.");
    await change();
    expect(b.chat.sent.map(({ text }) => text)).toEqual(["Change the name back.", "Rename the function.", "Change the name back."]);
    expect(b.chat.renamed).toHaveLength(1);
    await b.say("Change this chat's name back");
    expect(b.state.chat?.title).toBe("Review component");
  });

  it("leaves it to the agent too after something was typed to it", async () => {
    await b.enter();
    await b.say("Call this chat Mars");
    b.desk.type("Rename the function.");
    b.desk.sendTyped();
    await b.settle();
    await change();
    expect(b.chat.sent.map(({ text }) => text)).toEqual(["Rename the function.", "Change the name back."]);
    expect(b.chat.renamed).toHaveLength(1);
  });

  it("doesn't take names of nothing but small words for the same", async () => {
    b.chat.add({ id: "10", title: "The" });
    await b.enter();
    await b.say("Call this chat Our conversation");
    expect(b.announced).toEqual(["This chat is now called Our conversation."]);
  });

  it("has no name to put back in a chat that wasn't renamed", async () => {
    await b.enter();
    await b.say("Call this chat Mars");
    await b.say("Switch to the voice planning chat");
    await b.say("Change this chat's name back");
    expect(b.announced.at(-1)).toBe("There is no earlier name to go back to.");
    expect(b.chat.renamed).toHaveLength(1);
  });

  it("says when the name couldn't be confirmed, or was refused", async () => {
    await b.enter();
    b.chat.renamings = [unconfirmed, () => Promise.reject(new VoiceChatError("refused", "invalid"))];
    await b.say("Call this chat Mars");
    expect(b.announced.at(-1)).toBe("Couldn’t confirm the new name. Check the connection, then try again.");
    await b.say("Call this chat Mars");
    expect(b.announced.at(-1)).toBe("Slop-bot didn’t accept that name.");
    expect(b.state).toMatchObject({ chat: { title: "Review component" }, renamed: undefined });
  });

  it("names the chat when the user has gone elsewhere meanwhile", async () => {
    await b.enter();
    const { wait, finish } = hanging<ChatState>();
    b.chat.renamings = [wait];
    await b.say("Call this chat Mars");
    b.desk.select("8");
    await b.settle();
    finish({ ...idle, title: "Mars" });
    await b.settle();
    expect(b.state).toMatchObject({ chat: { id: "8", title: "Slop Voice planning" }, announcement: "Review component is now called Mars." });
  });

  it("speaks only of the last of two names given one after the other", async () => {
    await b.enter();
    const list = hanging<{ chats: ChatState[] }>();
    const answers = b.chat.list.bind(b.chat);
    b.chat.list = list.wait;
    void b.desk.rename({ id: "7", title: "Review component" }, "Mars");
    await b.settle();
    b.chat.list = answers;
    await b.desk.rename({ id: "7", title: "Mars" }, "Venus");
    list.finish({ chats: [] });
    await b.settle();
    expect(b.announced).toEqual(["This chat is now called Venus."]);
  });
});

describe("keeping chats apart", () => {
  it("leaves the old one at work, and never speaks its reply", async () => {
    await b.enter();
    await b.say("Fix the last two.");
    b.chat.update({ working: true, turn: "10" }, [said("10", "Fix the last two.")]);
    b.desk.select("8");
    await b.settle();
    // Too late: it isn't followed any more.
    b.chat.update({}, [reply("11", "10", "Both are fixed.")]);
    expect(b.spoken).toEqual([]);
    b.chat.snapshots["7"] = { chat: { ...idle, activity: "later" }, messages: [reply("11", "10", "Both are fixed.")], cursor: "11" };
    expect(b.desk.news({ ...idle, activity: "later" })).toBe("new");
    expect(b.desk.news({ ...idle, working: true })).toBe("working");
    expect(b.desk.news(idle)).toBeUndefined();
    b.desk.select("7");
    await b.settle();
    expect(b.announced.at(-1)).toContain("There is something new here.");
    b.chat.give({ kind: "status", status: "live" });
    b.chat.give({ kind: "update", ...b.chat.snapshots["7"], messages: [] });
    expect(b.spoken).toEqual([]);
    expect(b.state.messages.map(m => m.id)).toEqual(["11"]);
  });

  it("shows, and doesn't read out, a reply to what was said before going away and back", async () => {
    await b.enter();
    await b.say("Fix the last two.");
    b.desk.select("8");
    b.desk.select("7");
    await b.settle();
    b.chat.give({ kind: "status", status: "live" });
    b.chat.update({}, [reply("11", "10", "Both are fixed.")]);
    expect(b.state.messages.at(-1)?.text).toBe("Both are fixed.");
    expect(b.spoken).toEqual([]);
  });

  it("silences the old one's reply, and drops what comes of it late", async () => {
    await b.enter();
    await b.say("Go.");
    b.chat.update({}, [reply("11", "10", "Done.")]);
    b.desk.select("8");
    expect(b.stream.sent).toContainEqual({ kind: "stop_playback", playbackId: "playback-1" });
    await b.stream.receive({ kind: "speech_audio", playbackId: "playback-1", pcm: new Uint8Array(480) });
    expect(b.speakers[0].log.filter(line => line.startsWith("play"))).toEqual([]);
  });

  it("sends what was said before the switch to the chat it was said to", async () => {
    const first = hanging<{ message: string }>();
    b.chat.answers = [first.wait];
    await b.enter();
    await b.say("One.");
    await b.say("Two.");
    b.desk.select("8");
    await b.settle();
    expect(b.state).toMatchObject({ sending: false, question: undefined });
    await b.say("Three.");
    first.finish({ message: "10" });
    await b.settle();
    expect(b.chat.sent.map(({ chat, text }) => [chat, text])).toEqual([["7", "One."], ["8", "Three."], ["7", "Two."]]);
  });

  it("keeps a question with its chat, and asks again on coming back", async () => {
    await b.enter();
    await b.say("Merge ticket 7.", critical("7"));
    expect(b.announced).toEqual(["You said: Merge ticket 7. Ticket 7 is Fix the sweep. Is that right?"]);
    b.desk.select("8");
    await b.settle();
    expect(b.state.question).toBeUndefined();
    expect(b.desk.news(idle)).toBe("waiting");
    await b.say("Yes.");
    expect(b.chat.sent).toMatchObject([{ chat: "8", text: "Yes." }]);
    b.desk.select("7");
    await b.settle();
    expect(b.announced.slice(-2)).toEqual([
      "Now in Review component, for ticket 7, Fix the sweep.", "You said: Merge ticket 7. Ticket 7 is Fix the sweep. Is that right?",
    ]);
    await b.say("Yes.");
    expect(b.chat.sent[1]).toMatchObject({ chat: "7", text: "Merge ticket 7." });
  });

  it("asks where something goes that was written down after the switch", async () => {
    await b.enter();
    await b.hold();
    b.desk.release();
    b.desk.select("8");
    await b.settle();
    await b.written("Run the tests.");
    expect(b.chat.sent).toEqual([]);
    expect(b.announced.at(-1)).toBe("You said: Run the tests. That was to Review component. Send it there?");
    await b.say("Yes.");
    expect(b.chat.sent).toMatchObject([{ chat: "7", text: "Run the tests." }]);
  });

  it("reads that question again after the name of the next chat, and once", async () => {
    await b.enter();
    await b.handsFree();
    await b.starts();
    await b.ends();
    b.desk.select("8");
    await b.settle();
    await b.written("What is left?");
    const question = "You said: What is left. That was to Review component. Send it there?";
    expect(b.announced).toEqual(["Now in Slop Voice planning.", question]);
    b.chat.give({ kind: "status", status: "live" });
    await b.settle();
    expect(b.announced).toHaveLength(2);
    b.desk.select("9");
    await b.settle();
    expect(b.announced.slice(2)).toEqual(["Now in Slop Factory review.", question]);
  });

  it("keeps what is said in the new one apart from what is still being written down for the old", async () => {
    await b.enter();
    await b.handsFree();
    await b.starts();
    await b.ends();
    b.desk.select("8");
    await b.settle();
    b.isHeard();
    await b.goesOn();
    await b.written("Fix the bug.");
    await b.ends();
    await b.written("And test it.");
    expect(b.chat.sent).toMatchObject([{ chat: "8", text: "And test it.", action: "start" }]);
    expect(b.state.question).toMatchObject({ why: "moved", text: "Fix the bug.", chat: { id: "7" } });
  });
});

async function ask() {
  await b.enter();
  await b.say("Merge ticket 230.", critical("230"));
}

describe("answering aloud", () => {
  it("sends on a yes, whatever has been typed meanwhile", async () => {
    await ask();
    expect(b.announced).toEqual(["You said: Merge ticket 230. There is no ticket 230. Is that right?"]);
    b.desk.revise(b.state.question!.key, "Merge ticket 7.");
    await b.say("Yes, send it.");
    expect(b.chat.sent.map(p => p.text)).toEqual(["Merge ticket 7."]);
    expect(b.announced).toHaveLength(1);
  });

  it("isn't asked for again as the text is corrected on screen", async () => {
    await ask();
    b.desk.revise(b.state.question!.key, "Merge ticket 7.");
    await b.settle();
    expect(b.announced).toHaveLength(1);
  });

  it("sends nothing on a no", async () => {
    await ask();
    await b.say("No.");
    expect(b.state).toMatchObject({ question: undefined, notice: "Discarded. Nothing was sent." });
    expect(b.chat.sent).toEqual([]);
  });

  it("reads a corrected number back, which needs a yes of its own", async () => {
    b.tickets["234"] = "Fix the login page";
    await ask();
    await b.say("No, 234.", unclear("234"));
    expect(b.chat.sent).toEqual([]);
    expect(b.state.question?.text).toBe("Merge ticket 234.");
    expect(b.announced.at(-1)).toBe("You said: Merge ticket 234. Ticket 234 is Fix the login page. Is that right?");
    await b.say("Yes.");
    expect(b.chat.sent.map(p => p.text)).toEqual(["Merge ticket 234."]);
  });

  it("corrects a number that was written in words, by one that is too", async () => {
    await b.enter();
    for (const [text, words, answer] of [
      ["Merge ticket two hundred.", "two hundred", "No, two hundred and thirty-four."],
      ["Merge ticket Twenty-one.", "Twenty-one", "two thirty four"],
      ["Merge ticket 1,234.", "1,234", "234"],
    ]) {
      /* oxlint-disable no-await-in-loop -- one after another */
      await b.say(text, critical(words));
      expect(b.state.question?.doubts).toHaveLength(1);
      await b.say(answer);
      expect(b.state.question).toMatchObject({ text: "Merge ticket 234.", doubts: [{ words: "234", reason: "corrected" }] });
      await b.say("No.");
      /* oxlint-enable no-await-in-loop */
    }
    expect(b.chat.sent).toEqual([]);
  });

  it("takes an unclear “send” by the button only if it is sure enough for an answer", async () => {
    await ask();
    await b.say("Send.", unclear("Send"));
    expect(b.chat.sent).toEqual([]);
    await b.say("Send.", unclear("Send"), { sureToAnswer: true });
    expect(b.chat.sent.map(({ text }) => text)).toEqual(["Merge ticket 230."]);
  });

  it("asks again each time it can't tell, and never sends the answer", async () => {
    await ask();
    await b.say("Yes.", unclear("Yes"));
    expect(b.state.notice).toBe("That wasn’t clear enough to be sure of, so it didn’t answer the question. Say it again, or answer on screen.");
    expect(b.announced.at(-1)).toBe("That wasn’t clear enough to be sure of. You said: Merge ticket 230. Say “send”, “discard” or the right number. What would you like to do?");
    await b.say("Merge all of them.");
    await b.say("  ");
    expect(b.announced).toHaveLength(4);
    expect(b.state.question?.text).toBe("Merge ticket 230.");
    expect(b.chat.sent).toEqual([]);
  });

  it("silences the question first, so that nobody answers it with its own words", async () => {
    await ask();
    expect(b.state).toMatchObject({ speaking: true, reading: false });
    await b.hold();
    expect(b.stream.kinds().slice(-2)).toEqual(["stop_playback", "input_audio"]);
  });

  it("doesn't take something for an answer that was begun before the question", async () => {
    await b.enter();
    await b.hold();
    b.desk.release();
    await b.hold();
    await b.written("Merge ticket 230.", critical("230"));
    expect(b.announced).toEqual([]);
    b.desk.release();
    await b.written("Yes.");
    expect(b.chat.sent).toEqual([]);
    expect(b.state.question?.text).toBe("Merge ticket 230.");
  });

  it("does nothing with an answer to what was settled on screen meanwhile", async () => {
    await ask();
    await b.hold();
    b.desk.release();
    b.desk.forget(b.state.question!.key);
    await b.written("Yes.");
    expect(b.chat.sent).toEqual([]);
    expect(b.state.notice).toContain("already settled");
  });

  it("doesn't take an answer to one question for an answer to the next", async () => {
    await b.enter();
    await b.hold();
    b.desk.release();
    await b.hold();
    b.desk.release();
    await b.written("Merge ticket 230.", critical("230"));
    await b.hold();
    b.desk.release();
    b.desk.forget(b.state.question!.key);
    await b.written("Switch to the chat for ticket 999.", critical("999"));
    const { command } = b.state;
    expect(command).toBeDefined();
    await b.written("Yes.");
    expect(b.state.command).toBe(command);
    expect(b.state.notice).toContain("already settled");
  });

  it("asks again about a chat's name that wasn't heard clearly", async () => {
    await b.enter();
    await b.say("Open the slop chat");
    await b.say("Planning.", unclear("Planning"));
    expect(b.shown).toEqual([]);
    expect(b.announced.at(-1)).toBe("That wasn’t clear enough to be sure of. Which conversation? Say its name, “the first one”, “leave it” or “send as a message”. What would you like to do?");
    await b.say("Planning.");
    expect(b.shown).toEqual(["8"]);
  });

  it("leaves a command to the screen too after voice was lost", async () => {
    await b.enter();
    await b.say("Open the slop chat");
    await b.loses();
    await b.settle();
    expect(b.state.command?.aloud).toBe(false);
    const { microphones } = b;
    b.desk.press();
    expect(b.microphones).toBe(microphones);
  });

  it("is for the screen alone after voice was lost", async () => {
    await ask();
    await b.loses();
    await b.settle();
    expect(b.state.question?.aloud).toBe(false);
    const { microphones } = b;
    b.desk.press();
    expect(b.microphones).toBe(microphones);
  });

  it("isn't read out once it was answered on screen while the button was held", async () => {
    await askWhileHeld();
    answerOnScreen();
    await b.settle();
    expect(b.chat.sent).toMatchObject([{ text: "Merge ticket 230" }]);
    b.desk.release();
    expect(b.state.question).toBeUndefined();
    expect(b.announced).toEqual([]);
  });

  it("is read out after the button was held, if it is still open", async () => {
    await askWhileHeld();
    b.desk.revise(b.state.question!.key, "Merge ticket 230 now");
    b.desk.release();
    expect(b.announced).toEqual(["You said: Merge ticket 230. There is no ticket 230. Is that right?"]);
  });

  it("isn't asked again once it was answered on screen while the button was held", async () => {
    await ask();
    await b.hold();
    b.desk.release();
    await b.hold();
    await b.written("Merge all of them.");
    expect(b.state.notice).toContain("Merge all of them.");
    answerOnScreen();
    await b.settle();
    b.desk.release();
    expect(b.announced).toHaveLength(1);
  });

  it("is the only one read out of two, and the one that a yes is for, if the first was answered on screen", async () => {
    await b.enter();
    await b.hold();
    b.desk.release();
    await b.hold();
    b.desk.release();
    await b.hold();
    await b.written("Merge ticket 230", critical("230"));
    await b.written("Merge ticket 231", critical("231"));
    b.desk.forget(b.state.question!.key);
    await b.settle();
    b.desk.release();
    expect(b.announced).toEqual(["You said: Merge ticket 231. There is no ticket 231. Is that right?"]);
    await b.written("");
    await b.say("Yes.");
    expect(b.chat.sent).toMatchObject([{ text: "Merge ticket 231" }]);
  });

  it("falls silent as it is answered on screen, in all its parts, and lets a reply behind it be read", async () => {
    await b.enter();
    await b.say("Go on.");
    await b.say(`Merge ticket 230. ${"Then water the garden. ".repeat(20)}`, critical("230"));
    const parts = b.announced.length;
    expect(parts).toBeGreaterThan(1);
    b.chat.update({}, [reply("11", "10", "Done.")]);
    b.desk.forget(b.state.question!.key);
    await b.settle();
    const { sent } = b.stream;
    const stopped = new Set(sent.flatMap(m => m.kind === "stop_playback" ? [m.playbackId] : []));
    const silenced = sent.flatMap(m => m.kind === "speak" && stopped.has(m.playbackId) ? [m.source] : []);
    expect(silenced).toEqual(Array.from({ length: parts }, () => "announcement"));
    expect(b.spoken).toContain("Done.");
    expect(b.state).toMatchObject({ speaking: true, reading: true });
  });
});

// saysInOneGo says several things, the first for the agent: all of it is one request, with a short pause after each.
async function saysInOneGo(...all: (readonly [string, Doubt[]?])[]) {
  await b.enter();
  await b.handsFree();
  await b.starts();
  for (const [text, doubts] of [["How is it going?"] as const, ...all.slice(0, -1)]) {
    await b.ends(); // oxlint-disable-line no-await-in-loop -- one after another
    await b.goesOn(); // oxlint-disable-line no-await-in-loop -- as above
    await b.written(text, doubts); // oxlint-disable-line no-await-in-loop -- as above
  }
  await b.ends();
  await b.written(...all.at(-1)!);
  expect(b.chat.sent).toMatchObject([{ text: "How is it going?" }]);
}

async function goes(chat: string) {
  b.desk.select(chat);
  await b.settle();
}

describe("hands-free", () => {
  const working = { working: true, turn: "12" };

  it("goes on in the conversation switched to, and leaves the other's turn alone", async () => {
    await b.enter();
    b.chat.update(working);
    await b.handsFree();
    await b.utters("Switch to the slop voice chat.");
    expect(b.shown).toEqual(["8"]);
    expect(b.announced).toEqual(["Now in Slop Voice planning."]);
    expect(b.state.hands).toEqual({ muted: false, hearing: false });
    expect(b.microphones).toBe(1);
    await b.utters("What is left?");
    expect(b.chat.sent).toMatchObject([{ chat: "8", text: "What is left?" }]);
    expect(b.chat.cancelled).toEqual([]);
  });

  it("reads a question out hearing nothing, and listens again once it is answered on screen", async () => {
    await b.enter();
    await b.handsFree();
    b.desk.personalise({ sensitivity: "off" });
    await b.utters("Open the slop chat");
    expect(b.announced).toEqual(["Which one? First, Slop Voice planning. Second, Slop Factory review."]);
    expect(b.isHeard()).toBe(false);
    b.desk.pickChat(b.state.command!.key, "9");
    await b.settle();
    expect(b.shown).toEqual(["9"]);
    expect(b.isHeard()).toBe(true);
  });

  it("leaves a question that can then be answered with the button", async () => {
    await b.enter();
    await b.handsFree();
    b.desk.personalise({ sensitivity: "off" });
    await b.utters("Merge ticket 7", critical("7"));
    b.sounds();
    expect(b.isHeard()).toBe(false);
    b.desk.endHandsFree();
    await b.connect();
    await b.say("Yes.");
    expect(b.chat.sent).toMatchObject([{ text: "Merge ticket 7" }]);
  });

  describe("a question that is being read to someone who goes elsewhere", () => {
    const stays = "You said: Merge ticket 230. There is no ticket 230. Is that right?";
    const goesAlong = "You said: What is left. That was to Review component. Send it there?";
    const [review, planning, factory] = ["Now in Review component, for ticket 7, Fix the sweep.", "Now in Slop Voice planning.", "Now in Slop Factory review."];

    // One about what was said in this chat, which waits there.
    async function asksHere() {
      await b.enter();
      await b.handsFree();
      await b.utters("Merge ticket 230", critical("230"));
      b.sounds();
      expect(b.announced).toEqual([stays]);
    }

    // One about what was said to a chat that was left, which is asked anywhere.
    async function asksAnywhere() {
      await b.enter();
      await b.handsFree();
      await b.starts();
      await b.ends();
      b.desk.select("8");
      await b.settle();
      await b.finishes();
      await b.written("What is left?");
      b.sounds();
      expect(b.announced).toEqual([planning, goesAlong]);
    }

    const ends: [string, () => Promise<unknown>][] = [
      ["is written down", () => b.written("Hello there.")],
      ["can't be written down", () => b.isntWrittenDown()],
    ];

    it("isn't read in the next chat if it stays, but once on coming back", async () => {
      await asksHere();
      await b.starts();
      await goes("8");
      expect(b.state.question).toBeUndefined();
      expect(b.announced).toEqual([stays, planning]);
      await goes("7");
      expect(b.announced).toEqual([stays, planning, review, stays]);
    });

    it("is read once, after the chat's name, if it goes along", async () => {
      await asksAnywhere();
      await b.starts();
      await goes("9");
      expect(b.state.question).toMatchObject({ why: "moved" });
      expect(b.announced).toEqual([planning, goesAlong, factory, goesAlong]);
    });

    it.each(ends)("is read once if what was said %s only then", async (_, end) => {
      await asksAnywhere();
      await b.starts();
      await b.ends();
      await goes("9");
      await end();
      await b.settle();
      expect(b.announced).toEqual([planning, goesAlong, factory, goesAlong]);
    });

    it.each(ends)("is read after the chat's name if what was said %s before that is open", async (_, end) => {
      await asksAnywhere();
      await b.starts();
      await b.ends();
      const { wait, finish } = hanging<undefined>();
      const open = b.chat.open.bind(b.chat);
      vi.spyOn(b.chat, "open").mockImplementation(async id => {
        await wait();
        return open(id);
      });
      await goes("9");
      await end();
      await b.settle();
      expect(b.announced).toEqual([planning, goesAlong]);
      finish(undefined);
      await b.settle();
      expect(b.announced).toEqual([planning, goesAlong, factory, goesAlong]);
    });

    it.each(ends)("is read once on coming back if what was said %s only then", async (_, end) => {
      await asksHere();
      await b.starts();
      await b.ends();
      await goes("8");
      await goes("7");
      await end();
      await b.settle();
      expect(b.announced).toEqual([stays, planning, review, stays]);
    });

    it("goes along with the microphone off, and the page says so", async () => {
      await asksAnywhere();
      await goes("9");
      expect(b.microphones).toBe(0);
      expect(b.state.talk).toBe("off");
    });

    it("hears “stop” over it once the chat's name was said", async () => {
      await asksHere();
      await goes("8");
      await goes("7");
      expect(b.announced.slice(-2)).toEqual([review, stays]);
      expect(b.isHeard()).toBe(false);
      const [name] = b.stream.sent.flatMap(m => m.kind === "speak" ? [m.playbackId] : []).slice(-2);
      await b.finishes(name);
      b.sounds();
      expect(b.isHeard()).toBe(true);
      await b.utters("Stop.");
      expect(b.state).toMatchObject({ question: undefined, speaking: false });
      expect(b.chat.sent).toEqual([]);
    });

    it("is dropped by a “stop” that is written down only then", async () => {
      await asksAnywhere();
      await b.starts();
      await b.ends();
      await goes("9");
      await b.written("Stop.");
      expect(b.state).toMatchObject({ question: undefined, notice: "Discarded. Nothing was sent." });
      expect(b.chat.sent).toEqual([]);
    });
  });

  it("doesn't read a question in the next chat whose ticket was still being looked up", async () => {
    const { wait, finish } = hanging<undefined>();
    await b.enter();
    await b.handsFree();
    b.ticketsFound = wait();
    await b.utters("Merge ticket 230", critical("230"));
    const open = b.chat.open.bind(b.chat);
    const opening = hanging<undefined>();
    vi.spyOn(b.chat, "open").mockImplementation(async id => {
      await opening.wait();
      return open(id);
    });
    b.desk.select("8");
    await b.settle();
    finish(undefined);
    await b.settle();
    opening.finish(undefined);
    await b.settle();
    expect(b.announced).toEqual(["Now in Slop Voice planning."]);
  });

  it("doesn't read it before the next chat's name either, when that takes longer to look up", async () => {
    const [question, name] = [hanging<undefined>(), hanging<undefined>()];
    await b.enter("8");
    await b.handsFree();
    b.ticketsFound = question.wait();
    await b.utters("Merge ticket 230", critical("230"));
    b.ticketsFound = name.wait();
    await goes("7");
    question.finish(undefined);
    await b.settle();
    expect(b.announced).toEqual([]);
    name.finish(undefined);
    await b.settle();
    expect(b.announced).toEqual(["Now in Review component, for ticket 7, Fix the sweep."]);
  });

  describe("a command said right after another", () => {
    const here = "This is Review component, for ticket 7, Fix the sweep.";
    const notDone = "“Open the chat for ticket 47” wasn’t done.";
    const to47 = ["Open the chat for ticket 47.", critical("47")] as const;

    it("is done, and the one in doubt is said not to be", async () => {
      await saysInOneGo(to47, ["Which chat is this?"]);
      expect(b.state.command).toBeUndefined();
      expect(b.state.notice).toBe(notDone);
      expect(b.shown).toEqual([]);
      expect(b.announced).toEqual([here, notDone]);
    });

    it("is done, and the one that is still looked for is said not to be", async () => {
      await saysInOneGo(["Open the chat for ticket 47."], ["Which chat is this?"]);
      expect(b.shown).toEqual([]);
      expect(b.state.notice).toBe(notDone);
      expect(b.announced).toEqual([here, notDone]);
    });

    it("goes to another chat, which is named before what wasn't done", async () => {
      await saysInOneGo(to47, ["Open the planning chat."]);
      expect(b.shown).toEqual(["8"]);
      expect(b.state.notice).toBe(notDone);
      expect(b.announced).toEqual(["Now in Slop Voice planning.", notDone]);
    });

    it("asks something, after what wasn't done", async () => {
      await saysInOneGo(to47, ["Open the chat for ticket 48.", critical("48")]);
      expect(b.state.command).toMatchObject({ text: "Open the chat for ticket 48." });
      expect(b.announced).toHaveLength(2);
      expect(b.announced[0]).toBe(notDone);
      expect(b.announced[1]).toContain("Switch to the conversation for ticket 48?");
    });

    it.each(["47", "48"])("leaves the user free to say the other again, or put it right, as they hear that it wasn't done: %s", async ticket => {
      await saysInOneGo(to47, ["Which chat is this?"]);
      b.sounds();
      const text = `Open the chat for ticket ${ticket}.`;
      await b.utters(text, critical(ticket));
      expect(b.state.command).toMatchObject({ text });
    });

    it("is asked about once if it is the same", async () => {
      await saysInOneGo(to47, to47);
      expect(b.state.command).toMatchObject({ text: "Open the chat for ticket 47." });
      expect(b.state.notice).toBeUndefined();
      expect(b.announced).toHaveLength(1);
    });

    it("is told of beside the other when the user had gone elsewhere before both were written down", async () => {
      await b.enter();
      await b.handsFree();
      await b.starts();
      await b.ends();
      await b.goesOn();
      await b.stream.receive({ kind: "turn_ended", utterance: 2, lastSpeechSample: undefined });
      b.desk.select("8");
      await b.settle();
      await b.written("Which chat is this?");
      await b.written("Show my chats.");
      expect(b.state.notice).toBe("You said “Which chat is this?” and have moved since, so nothing was done. You said “Show my chats.” and have moved since, so nothing was done.");
    });

    it("isn't told that a new chat wasn't made, as it is", async () => {
      await saysInOneGo(["Start a new chat called Garden."], ["Which chat is this?"]);
      expect(b.state.notice).toBeUndefined();
      expect(b.announced.join()).not.toContain("wasn’t done");
      expect(b.announced.join()).toContain("Garden was made");
    });
  });

  it("has the microphone off while the page shows something else", async () => {
    await b.enter();
    await b.handsFree();
    b.desk.setAway(true);
    expect(b.microphones).toBe(0);
    b.desk.setAway(false);
    await b.settle();
    expect(b.microphones).toBe(1);
  });

  it("ends once the chat is archived", async () => {
    await b.enter();
    await b.handsFree();
    b.chat.update({ archived: true });
    expect(b.state).toMatchObject({ hands: undefined, talk: "off" });
    expect(b.microphones).toBe(0);
  });
});

describe("a running turn", () => {
  it("isn't cancelled by an answer, whatever it is", async () => {
    await b.enter();
    b.chat.update({ working: true, turn: "12" });
    await b.say("Merge ticket 7", critical("7"));
    await b.say("Cancel the turn.");
    expect(b.state.question).toMatchObject({ text: "Merge ticket 7" });
    await b.say("Stop.");
    expect(b.state.question).toBeUndefined();
    expect(b.chat.cancelled).toEqual([]);
    expect(b.chat.sent).toEqual([]);
  });

  it("isn't cancelled if the user goes elsewhere as the page asks whether to cancel it", async () => {
    await b.enter();
    b.chat.update({ working: true, turn: "12" });
    await b.say("Cancel the turn.", unclear("Cancel"));
    expect(b.state.doubtfulCancel).toMatchObject({ turn: "12" });
    b.desk.select("8");
    await b.settle();
    expect(b.state.doubtfulCancel).toBeUndefined();
    expect(b.chat.cancelled).toEqual([]);
  });

  describe("with something else in doubt", () => {
    beforeEach(() => { vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout", "performance"] }); });
    afterEach(() => { vi.useRealTimers(); });

    const asked = "You said: Merge ticket 7. Ticket 7 is Fix the sweep. Is that right?";

    it("is asked about first, and alone", async () => {
      await saysBoth("Merge ticket 7", critical("7"));
      expect(b.state.doubtfulCancel).toMatchObject({ turn: "12" });
      expect(b.state.question).toBeUndefined();
      expect(b.announced).toEqual(["Cancel the turn?"]);
      expect(b.isHeard()).toBe(false);
    });

    it.each<[string, () => unknown, number]>([
      ["cancelled", () => b.desk.cancelTurn(b.state.doubtfulCancel!), 1],
      ["left to go on", () => b.desk.keepTurn(), 0],
    ])("has the rest asked aloud once it is %s", async (_, answer, cancelled) => {
      await saysBoth("Merge ticket 7", critical("7"));
      await answer();
      await b.settle();
      expect(b.chat.cancelled).toHaveLength(cancelled);
      expect(b.state).toMatchObject({ doubtfulCancel: undefined, question: { text: "Merge ticket 7", aloud: true } });
      expect(b.announced).toEqual(["Cancel the turn?", asked]);
      expect(b.chat.sent).toEqual([]);
      await heardOut(b);
      await b.utters("Yes.");
      expect(b.chat.sent).toMatchObject([{ text: "Merge ticket 7" }]);
    });

    it("has a command wait for it, too", async () => {
      await saysBoth("Open the chat for ticket 47.", critical("47"));
      expect(b.state.command).toBeUndefined();
      expect(b.announced).toEqual(["Cancel the turn?"]);
      b.desk.keepTurn();
      await b.settle();
      expect(b.state.command).toMatchObject({ ask: { kind: "confirm" } });
      expect(b.announced).toHaveLength(2);
    });

    it("has what comes up meanwhile wait for it", async () => {
      await b.enter();
      b.chat.update({ working: true, turn: "12" });
      await b.handsFree();
      const { wait, finish } = hanging<undefined>();
      b.chat.answers = [() => wait().then(unconfirmed)];
      await b.utters("Run the tests.");
      await b.utters("Cancel the turn.", unclear("Cancel"));
      finish(undefined);
      await b.settle();
      expect(b.state.doubtfulCancel).toBeDefined();
      expect(b.state.question).toBeUndefined();
      b.desk.keepTurn();
      expect(b.state.question).toMatchObject({ text: "Run the tests.", why: "unknown" });
    });

    it("still takes an answer that was begun before it", async () => {
      await answersBefore("Yes.");
      expect(b.chat.sent).toMatchObject([{ text: "Merge ticket 7" }]);
    });

    it("says that it asks again, if that was no answer", async () => {
      await answersBefore("Banana.");
      expect(b.state.notice).toBe("That sounded like “Banana.”. You’ll be asked again.");
      b.desk.keepTurn();
      expect(b.state.question).toMatchObject({ text: "Merge ticket 7" });
      expect(b.chat.sent).toEqual([]);
    });

    it("has the rest read once, however long its words took to find", async () => {
      const { wait, finish } = hanging<undefined>();
      await b.enter();
      b.chat.update({ working: true, turn: "12" });
      b.ticketsFound = wait();
      await b.hold();
      b.desk.release();
      await b.hold();
      b.desk.release();
      await b.written("Merge ticket 7", critical("7"));
      await b.written("Cancel the turn.", unclear("Cancel"));
      b.desk.keepTurn();
      finish(undefined);
      await b.settle();
      expect(b.announced.filter(text => text === asked)).toHaveLength(1);
    });

    it("leaves none of it to another chat", async () => {
      await saysBoth("Merge ticket 7", critical("7"));
      b.desk.select("8");
      await b.settle();
      expect(b.state.doubtfulCancel).toBeUndefined();
      expect(b.state.question).toBeUndefined();
      b.desk.select("7");
      await b.settle();
      expect(b.state.question).toMatchObject({ text: "Merge ticket 7" });
    });
  });
});
