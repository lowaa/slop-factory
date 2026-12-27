import { afterEach, beforeEach, expect, it, vi } from "vitest";
import type { Doubt } from "@slop-factory/voice";
import { VoiceBench } from "../test/voice";
import { pass } from "../test/voice_clock";

const critical = (words: string): Doubt[] => [{ words, reason: "critical" }];
const garden = "You said “Call this chat Garden.” and have moved since, so nothing was done.";
const which = "You said “Which chat is this?” and have moved since, so nothing was done.";
const failed = "Couldn’t write that down, so it wasn’t sent. Try again.";
const lost = "The connection was lost before that was written down, so it wasn’t sent. Say it again.";
let b: VoiceBench;

beforeEach(async () => {
  vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout", "performance"] });
  b = new VoiceBench();
  b.chat.add({ id: "8", title: "Slop Voice planning" });
  await b.enter();
  await b.handsFree();
});
afterEach(() => {
  b.desk.leave();
  vi.useRealTimers();
});

// All of it is said in one go. The last isn't written down yet as the user goes elsewhere.
async function saysAndMoves(...all: string[]) {
  await b.starts();
  for (const text of all) {
    await b.ends(); // oxlint-disable-line no-await-in-loop -- one after another
    await b.goesOn(); // oxlint-disable-line no-await-in-loop -- as above
    await b.written(text); // oxlint-disable-line no-await-in-loop -- as above
  }
  await b.ends();
  b.desk.select("8");
  await b.settle();
}

it.each([["failed", failed], ["disconnected", lost]])("tells of commands that were written down, too, when the rest of them %s", async (reason, notice) => {
  await saysAndMoves("How is it going?", "Call this chat Garden.", "Which chat is this?");
  await b.isntWrittenDown(reason);
  await b.settle();
  expect(b.state.notice).toBe(`${garden} ${which} ${notice}`);
  expect(b.state.question).toMatchObject({ why: "moved", text: "How is it going?" });
});

it("goes on telling of a command as the page has something else to tell", async () => {
  await saysAndMoves("Call this chat Garden.");
  await b.isntWrittenDown();
  await pass(b, 1000);
  expect(b.state.notice).toBe(`${failed} ${garden}`);
});

it("goes on telling of a command as the page ends hands-free by itself", async () => {
  await saysAndMoves("How is it going?", "Call this chat Garden.", "Which chat is this?");
  await b.isntWrittenDown();
  b.chat.give({ kind: "status", status: "reconnecting" });
  await pass(b, 10_000);
  expect(b.state.hands).toBeUndefined();
  expect(b.state.notice).toBe(`${garden} ${which} Hands-free ended, as Slop-bot can’t be reached. Start it again once it is back.`);
});

it("tells of all that was said over a question that is gone", async () => {
  await b.utters("Merge ticket 230", critical("230"));
  b.sounds();
  await b.starts();
  await b.ends();
  await b.goesOn();
  b.desk.forget(b.state.question!.key);
  await b.settle();
  await b.written("And test it.");
  await b.ends();
  await b.written("Then tell me.");
  expect(b.state.notice).toContain("“And test it.”");
  expect(b.state.notice).toContain("“Then tell me.”");
});

it("goes on telling of a command as the chat takes no more", async () => {
  await saysAndMoves("How is it going?", "Which chat is this?");
  await b.isntWrittenDown();
  b.chat.update({ archived: true });
  await b.settle();
  expect(b.state.hands).toBeUndefined();
  expect(b.state.notice).toBe(`${which} ${failed}`);
});

it.each([
  ["the page's own voice", "Now in Slop Voice planning."],
  ["a cough", ""],
  ["nobody's", "Thank you."],
])("goes on telling of a command as the microphone hears %s", async (_, heard) => {
  await saysAndMoves("How is it going?", "Which chat is this?");
  await b.isntWrittenDown();
  b.desk.forget(b.state.question!.key);
  await b.settle();
  await b.utters(heard, heard === "Thank you." ? [{ words: "", reason: "made_up" }] : []);
  expect(b.state.notice).toContain(which);
});

it("is done with it once the user says something else", async () => {
  await saysAndMoves("How is it going?", "Which chat is this?");
  await b.isntWrittenDown();
  b.desk.forget(b.state.question!.key);
  await b.endsQuestion();
  await b.utters("Fix the bug.");
  expect(b.state.notice).toBeUndefined();
  expect(b.chat.sent).toMatchObject([{ text: "Fix the bug." }]);
});
