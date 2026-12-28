import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { idle, reply, said, VoiceBench } from "../test/voice";
import { Outbox, type OutboxPorts } from "./outbox";
import { SpokenRequest } from "./spoken_request";
import { VoiceChatError } from "./voice_chat";

let b: VoiceBench;
beforeEach(async () => {
  b = new VoiceBench();
  await b.enter();
  await b.handsFree();
});
afterEach(() => { b.desk.leave(); });

const merge = [{ words: "234", reason: "critical" as const }];
const running = { working: true, turn: "10" };
const sent = () => b.chat.sent.map(({ text, action, ...rest }) => [action, text, "turn" in rest ? rest.turn : undefined]);

// The agent is at work on what was said first, which is message 10.
async function asked(text = "Fix the bug.") {
  await b.utters(text);
  b.chat.update(running, [said("10", text)]);
}

// A pause ended a turn, and the user goes on before it is written down.
async function cut(first: string, second: string, doubts: typeof merge = []) {
  await b.starts();
  await b.ends();
  await b.goesOn();
  await b.written(first, doubts);
  expect(b.chat.sent).toEqual([]);
  expect(b.state.question).toBeUndefined();
  await b.ends();
  await b.written(second);
}

describe("a request with a pause in it", () => {
  it("is one prompt if the user goes on before the first of it was sent", async () => {
    await cut("Fix the bug.", "But change nothing yet.");
    expect(sent()).toEqual([["start", "Fix the bug. But change nothing yet.", undefined]]);
  });

  it("is sent as far as it got if the rest was only noise", async () => {
    await cut("Fix the bug.", "");
    expect(sent()).toEqual([["start", "Fix the bug.", undefined]]);
  });

  it("is sent as far as it got if the rest couldn't be written down", async () => {
    await b.starts();
    await b.ends();
    await b.goesOn();
    await b.written("Fix the bug.");
    await b.isntWrittenDown();
    await b.settle();
    expect(sent()).toEqual([["start", "Fix the bug.", undefined]]);
  });

  it("is sent as far as it got if the rest was lost after it was said", async () => {
    await b.starts();
    await b.ends();
    await b.goesOn();
    await b.written("Fix the bug.");
    await b.ends();
    await b.isntWrittenDown();
    await b.settle();
    expect(sent()).toEqual([["start", "Fix the bug.", undefined]]);
  });

  it("is sent as far as it got if the microphone is muted in the middle", async () => {
    await b.starts();
    await b.ends();
    await b.goesOn();
    await b.written("Fix the bug.");
    b.desk.mute(true);
    await b.settle();
    expect(sent()).toEqual([["start", "Fix the bug.", undefined]]);
    expect(b.state.notice).toContain("Nothing of it was sent");
  });

  it("joins the turn at work on the first of it, whose reply answers it all", async () => {
    await asked();
    await b.utters("But change nothing yet.");
    expect(sent().at(-1)).toEqual(["join", "But change nothing yet.", "10"]);
    b.chat.update({}, [reply("12", "10", "Here is what I would do.")]);
    expect(b.spoken).toEqual(["Here is what I would do."]);
    b.sounds();
    b.desk.select(undefined);
    expect(b.reported).toMatchObject([{ outcome: "spoken" }]);
  });

  it("joins a turn that the page hasn't been told of yet", async () => {
    await b.utters("Fix the bug.");
    const { chat } = b.chat.snapshots["7"];
    b.chat.snapshots["7"] = { ...b.chat.snapshots["7"], chat: { ...chat, ...running } };
    await b.utters("But change nothing yet.");
    expect(sent().at(-1)).toEqual(["join", "But change nothing yet.", "10"]);
  });

  it("is sent once though the user goes on while the page looks at the chat", async () => {
    await asked();
    let look!: () => void;
    const open = b.chat.open.bind(b.chat);
    b.chat.open = chat => new Promise<void>(resolve => { look = resolve; }).then(() => open(chat));
    await b.utters("But change nothing yet.");
    await b.starts();
    b.chat.open = open;
    look();
    await b.settle();
    await b.ends();
    await b.written("And tell me why.");
    expect(sent().slice(1)).toEqual([["join", "But change nothing yet.", "10"], ["join", "And tell me why.", "10"]]);
  });

  it("isn't sent twice if the user goes on while nobody knows whether it arrived", async () => {
    await asked();
    await b.starts();
    await b.ends();
    await b.goesOn();
    b.chat.answers = [() => Promise.reject(new VoiceChatError("unknown", "unreachable"))];
    await b.written("");
    await b.ends();
    await b.written("And test it.");
    expect(b.state.question).toMatchObject({ why: "unknown", text: "And test it." });
    expect(b.microphones).toBe(0);
    expect(b.chat.sent).toHaveLength(2);
  });

  it("joins a prompt that still waits for its turn", async () => {
    b.chat.update({ working: true, turn: "5" });
    await b.utters("Merge it.");
    b.chat.update({ working: true, turn: "5", queued: ["10"] });
    await b.utters("If it passes.");
    b.chat.update({ working: true, turn: "5", queued: ["10", "11"] });
    await b.utters("And tell me.");
    expect(sent()).toEqual([["queue", "Merge it.", "5"], ["join", "If it passes.", "10"], ["join", "And tell me.", "10"]]);
  });

  it("joins what was being sent as the user went on", async () => {
    let answer!: (sent: { message: string }) => void;
    b.chat.answers = [() => new Promise(resolve => { answer = resolve; })];
    await b.utters("Fix the bug.");
    await b.utters("But change nothing yet.");
    expect(b.chat.sent).toHaveLength(1);
    b.chat.update(running);
    answer({ message: "10" });
    await b.settle();
    expect(sent().at(-1)).toEqual(["join", "But change nothing yet.", "10"]);
  });

  it("goes on in a new turn if the first ended meanwhile", async () => {
    await asked();
    b.chat.answers = [() => {
      b.chat.update({}, [reply("11", "10", "Fixed.")]);
      return Promise.reject(new VoiceChatError("refused", "changed"));
    }];
    await b.utters("And test it.");
    expect(sent().slice(1)).toEqual([["join", "And test it.", "10"], ["start", "And test it.", undefined]]);
    expect(b.spoken).toEqual([]);
    expect(b.state.unspoken).toEqual(["11"]);
    b.chat.update({}, [reply("13", "12", "Tested.")]);
    expect(b.spoken).toEqual(["Tested."]);
  });
});

describe("a reply to only a part of a request", () => {
  it("isn't said once more was asked, but is marked on screen", async () => {
    await asked("What is seven times eight?");
    b.chat.update({}, [reply("11", "10", "56")]);
    expect(b.spoken).toEqual(["56"]);
    await b.starts();
    expect(b.stream.kinds()).toContain("stop_playback");
    expect(b.state).toMatchObject({ speaking: false, told: [], unspoken: [] });
    await b.ends();
    await b.written("And add ten.");
    expect(sent().at(-1)).toEqual(["start", "And add ten.", undefined]);
    expect(b.state.unspoken).toEqual(["11"]);
    b.chat.update({}, [reply("13", "11", "66")]);
    expect(b.spoken).toEqual(["56", "66"]);
  });

  it("isn't said if it comes after the rest began a turn", async () => {
    await asked();
    const { chat } = b.chat.snapshots["7"];
    b.chat.snapshots["7"] = { ...b.chat.snapshots["7"], chat: { ...chat, working: false, turn: undefined } };
    await b.utters("And test it.");
    expect(sent().at(-1)).toEqual(["start", "And test it.", undefined]);
    b.chat.update({ working: true, turn: "11" }, [reply("12", "10", "Fixed.")]);
    expect(b.spoken).toEqual([]);
    expect(b.state.unspoken).toEqual(["12"]);
  });

  it("isn't said once a third part was asked", async () => {
    await asked();
    await b.utters("And test it.");
    b.chat.update({}, [reply("12", "10", "Fixed and tested.")]);
    await b.utters("And merge it.");
    expect(sent().at(-1)).toEqual(["start", "And merge it.", undefined]);
    expect(b.spoken).toEqual(["Fixed and tested."]);
    expect(b.state.unspoken).toEqual(["12"]);
  });

  it("is said after no more progress than must be heard", async () => {
    await asked();
    b.desk.personalise({ progress: "all" });
    await b.starts();
    b.chat.update(running, [reply("11", "10", "Looking."), reply("12", "10", "Found it.")]);
    b.chat.update({}, [reply("13", "10", "Fixed.")]);
    await b.ends();
    await b.written("");
    const heard = b.stream.sent.flatMap(m => m.kind === "speak" ? [[m.text, m.source === "progress" && m.noMilestone]] : []);
    expect(heard).toEqual([["Looking.", true], ["Found it.", true], ["Fixed.", false]]);
  });

  it("is said after all if it was only noise", async () => {
    await asked();
    await b.starts();
    b.chat.update({}, [reply("11", "10", "Fixed.")]);
    expect(b.spoken).toEqual([]);
    await b.ends();
    await b.written("");
    expect(b.spoken).toEqual(["Fixed."]);
    expect(b.state.unspoken).toEqual([]);
  });

  it("isn't said if the rest got a turn of its own", async () => {
    await asked();
    await b.utters("And test it.");
    b.chat.update({ working: true, turn: "11" }, [reply("12", "10", "Fixed.")]);
    expect(b.spoken).toEqual([]);
    expect(b.state.unspoken).toEqual(["12"]);
    b.chat.update({}, [reply("13", "11", "Tested.")]);
    expect(b.spoken).toEqual(["Tested."]);
  });

  it("is said if it turns out to have had the rest in mind", async () => {
    await asked();
    let answer!: (sent: { message: string }) => void;
    b.chat.answers = [() => new Promise(resolve => { answer = resolve; })];
    await b.utters("But change nothing yet.");
    b.chat.update({}, [reply("12", "10", "Here is what I would do.")]);
    expect(b.spoken).toEqual([]);
    answer({ message: "11" });
    await b.settle();
    expect(b.spoken).toEqual(["Here is what I would do."]);
  });

  it("is said after all if the user discards the rest", async () => {
    await asked();
    await b.starts();
    b.chat.update({}, [reply("11", "10", "Fixed.")]);
    b.chat.answers = [() => Promise.reject(new VoiceChatError("refused", "busy"))];
    await b.ends();
    await b.written("And test it.");
    expect(b.spoken).toEqual([]);
    b.desk.forget(b.state.question!.key);
    await b.settle();
    expect(b.spoken).toEqual(["Fixed."]);
  });

  it("is told from the reply to the rest, though that comes before the receipt", async () => {
    await asked();
    b.chat.answers = [() => new Promise(() => { /* it is slow */ })];
    await b.utters("And test it.");
    const { requestId } = b.chat.sent.at(-1)!;
    b.chat.update({}, [reply("11", "10", "Fixed."), { ...said("12", "And test it."), requestId }, reply("13", "12", "Tested.")]);
    expect(b.spoken).toEqual(["Tested."]);
    expect(b.state.unspoken).toEqual(["11"]);
  });

  it("isn't said if the rest turns out to have a turn of its own", async () => {
    await asked();
    let answer!: (sent: { message: string }) => void;
    b.chat.answers = [() => new Promise(resolve => { answer = resolve; })];
    await b.utters("And test it.");
    b.chat.update({ working: true, turn: "11" }, [reply("12", "10", "Fixed.")]);
    answer({ message: "11" });
    await b.settle();
    b.chat.update({}, [reply("13", "11", "Tested.")]);
    expect(b.spoken).toEqual(["Tested."]);
    expect(b.state.unspoken).toEqual(["12"]);
  });

  it("isn't said if hands-free ends before it was heard, and is marked", async () => {
    await asked();
    await b.starts();
    b.chat.update({}, [reply("11", "10", "Fixed.")]);
    b.desk.endHandsFree();
    expect(b.spoken).toEqual([]);
    expect(b.state.unspoken).toEqual(["11"]);
  });
});

describe("a request is over", () => {
  it("once the user hears a reply", async () => {
    await asked();
    b.chat.update({}, [reply("11", "10", "Fixed.")]);
    const playing = b.sounds();
    b.chat.update({ working: true, turn: "10" });
    await b.starts(playing);
    await b.ends();
    await b.written("Now the tests.");
    expect(sent().at(-1)).toEqual(["queue", "Now the tests.", "10"]);
  });

  it("once the user hears how it is going", async () => {
    await asked();
    b.desk.personalise({ progress: "all" });
    b.chat.update(running, [reply("11", "10", "Looking."), reply("12", "10", "Found it.")]);
    b.sounds();
    await b.utters("Then the tests.");
    expect(sent().at(-1)).toEqual(["queue", "Then the tests.", "10"]);
  });

  it("with the button, once it is let go", async () => {
    b.desk.endHandsFree();
    await b.connect();
    await b.say("Fix the bug.");
    b.chat.update(running);
    await b.say("Then the tests.");
    expect(sent().at(-1)).toEqual(["queue", "Then the tests.", "10"]);
  });
});

describe("what needs a yes", () => {
  it("is asked about once, and of the whole", async () => {
    await cut("Merge ticket 234.", "But only if it passes.", merge);
    expect(b.state.question).toMatchObject({ text: "Merge ticket 234. But only if it passes.", doubts: merge });
    expect(b.announced).toHaveLength(1);
    expect(b.chat.sent).toEqual([]);
  });

  it("can be gone on with until the question is heard", async () => {
    b.desk.personalise({ sensitivity: "off" });
    await b.utters("Merge ticket 234.", merge);
    expect(b.microphones).toBe(1);
    await b.starts();
    expect(b.state.question).toBeUndefined();
    await b.ends();
    await b.written("But only if it passes.");
    expect(b.state.question?.text).toBe("Merge ticket 234. But only if it passes.");
    expect(b.announced).toHaveLength(2);
    expect(b.microphones).toBe(1);
    b.sounds();
    expect(b.isHeard()).toBe(false);
    b.desk.answer(b.state.question!.key, b.state.question!.text);
    await b.settle();
    expect(sent()).toEqual([["start", "Merge ticket 234. But only if it passes.", undefined]]);
  });

  it("isn't asked about if the user goes on while the page finds the words for it", async () => {
    let found!: () => void;
    b.ticketsFound = new Promise(resolve => { found = resolve; });
    await b.utters("Merge ticket 234.", merge);
    await b.starts();
    found();
    await b.settle();
    expect(b.announced).toEqual([]);
    expect(b.microphones).toBe(1);
  });

  it("can be gone on with while the page finds the words for it, but not in quiet hours, when nobody hears them", async () => {
    b.ticketsFound = new Promise(() => { /* still asked for */ });
    await b.utters("Merge ticket 234.", merge);
    expect(b.isHeard()).toBe(true);
    b.desk.forget(b.state.question!.key);
    b.desk.personalise({ quietHours: "00:00-23:59" });
    await b.utters("Merge ticket 234.", merge);
    expect(b.isHeard()).toBe(false);
  });

  it("is asked about again, once, if it was only noise", async () => {
    await b.utters("Merge ticket 234.", merge);
    await b.utters("");
    expect(b.state.question?.text).toBe("Merge ticket 234.");
    expect(b.announced).toHaveLength(2);
  });
});

describe("a command to the page", () => {
  it("is understood though a pause cut it in two", async () => {
    await cut("Which chat", "is this?");
    expect(b.chat.sent).toEqual([]);
    expect(b.announced.join()).toContain("Review component");
  });

  it("is understood as a whole though its beginning is one too", async () => {
    await cut("New chat", "for ticket 7");
    expect(b.chat.created).toMatchObject([{ scope: { kind: "ticket", target: "7" } }]);
  });

  it("is still one right after something for the agent", async () => {
    await cut("Fix the bug.", "Which chat is this?");
    expect(sent()).toEqual([["start", "Fix the bug.", undefined]]);
    expect(b.announced.join()).toContain("Review component");
  });

  it("leaves the reply that it held back to be said", async () => {
    await asked();
    b.chat.update({}, [reply("11", "10", "Fixed.")]);
    await b.utters("Which chat is this?");
    expect(b.spoken).toEqual(["Fixed.", "Fixed."]);
  });

  it("leaves the reply that it held back as unread, once an earlier one is heard", async () => {
    const madeUp = [{ words: "", reason: "made_up" as const }];
    await b.utters("Fix the bug.");
    await b.utters("Bye.", madeUp);
    await b.utters("See you.", madeUp);
    const [first, second] = b.state.held;
    b.chat.update({}, [reply("11", "10", "Done.")]);
    b.desk.sendHeld(first.key);
    await b.settle();
    b.chat.answers = [() => new Promise(() => { /* on its way */ })];
    b.desk.sendHeld(second.key);
    await b.settle();
    b.chat.update({}, [reply("13", "11", "Bye.")]);
    expect(b.state.unspoken).toEqual([]);
    b.sounds();
    await b.settle();
    expect(b.spoken).toEqual(["Done."]);
    expect(b.state.unspoken).toEqual(["13"]);
  });

  it("such as silence drops the reply that it held back", async () => {
    await asked();
    b.chat.update({}, [reply("11", "10", "Fixed.")]);
    await b.utters("Stop.");
    expect(b.spoken).toEqual(["Fixed."]);
    expect(b.chat.sent).toHaveLength(1);
  });
});

const chat = { id: "7", title: "Seven" };
const outboxOf = (send: OutboxPorts["send"]) => new Outbox({
  selected: () => "7", look: () => Promise.resolve({ chat: { ...chat, ...idle }, cursor: "" }), send,
  sending: vi.fn(), settled: vi.fn(), delivered: vi.fn(), changed: vi.fn(),
});

it("is taken back whole, what the user wants sent as it is included, before the chat goes on to what isn't part of it", async () => {
  const request = new SpokenRequest(chat);
  const send = vi.fn<OutboxPorts["send"]>(() => Promise.resolve({ message: "10" }));
  const outbox = outboxOf(send);
  outbox.add({ chat, text: "Merge ticket 234.", doubts: merge, request });
  outbox.add({ chat, text: "And test it.", doubts: [], request }, true);
  outbox.add({ chat, text: "Something else.", doubts: [] });
  expect(outbox.takeBack(request).map(({ text }) => text)).toEqual(["Merge ticket 234.", "And test it."]);
  await b.settle();
  expect(send.mock.calls.map(([{ text }]) => text)).toEqual(["Something else."]);
});

it("isn't taken back once it may have arrived", async () => {
  const request = new SpokenRequest(chat);
  const outbox = outboxOf(() => Promise.reject(new VoiceChatError("unknown", "unreachable")));
  outbox.add({ chat, text: "Fix the bug.", doubts: [], request });
  outbox.add({ chat, text: "And test it.", doubts: [], request });
  await b.settle();
  expect(outbox.question?.why).toBe("unknown");
  expect(outbox.takeBack(request).map(({ text }) => text)).toEqual(["And test it."]);
});

it("leaves alone what may have arrived when the user goes on, and takes the rest of it along", async () => {
  let fail!: (reason: Error) => void;
  b.chat.answers = [() => new Promise((_, reject) => { fail = reject; })];
  await b.utters("Fix the bug.");
  await b.utters("And test it.");
  await b.starts();
  fail(new VoiceChatError("unknown", "unreachable"));
  await b.settle();
  await b.ends();
  await b.written("Then tell me.");
  const { key, text, why } = b.state.question!;
  expect([why, text]).toEqual(["unknown", "Fix the bug."]);
  b.desk.answer(key, text);
  await b.settle();
  expect(b.chat.sent.map(prompt => prompt.text)).toEqual(["Fix the bug.", "Fix the bug.", "And test it. Then tell me."]);
  expect(b.chat.sent[1].requestId).toBe(b.chat.sent[0].requestId);
});

it("takes along what waits behind a question if the user goes on, and sends it once", async () => {
  await b.starts();
  await b.ends();
  await b.goesOn();
  await b.written("Merge ticket 234.", merge);
  await b.ends();
  await b.goesOn();
  await b.written("Which chat is this?");
  await b.ends();
  await b.written("And test it.");
  expect(b.state.question?.text).toBe("Merge ticket 234.");
  expect(b.chat.sent).toEqual([]);
  await b.starts();
  await b.settle();
  expect(b.chat.sent).toEqual([]);
  await b.ends();
  await b.written("Then tell me.");
  expect(b.chat.sent).toEqual([]);
  const { key, text } = b.state.question!;
  expect(text).toBe("Merge ticket 234. And test it. Then tell me.");
  b.desk.answer(key, text);
  await b.settle();
  expect(b.chat.sent.map(prompt => prompt.text)).toEqual([text]);
});

it("keeps to the chat in which it was begun", async () => {
  b.chat.add({ id: "8", title: "Another" });
  await asked();
  await b.starts();
  await b.ends();
  b.desk.select("8");
  await b.settle();
  await b.written("And test it.");
  expect(b.chat.sent).toHaveLength(1);
  expect(b.state.question).toMatchObject({ why: "moved", text: "And test it.", chat: { id: "7" } });
});
