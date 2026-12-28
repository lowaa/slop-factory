import type { Doubt } from "@slop-factory/voice";
import { said, type VoiceBench } from "./voice";
import { heardOut, pass } from "./voice_clock";

// Every kind of question that the page asks aloud, hands-free, each heard to its end.

const brief = (words: string): Doubt[] => [{ words, reason: "brief" }];
const critical = (words: string): Doubt[] => [{ words, reason: "critical" }];

async function holds(b: VoiceBench, ...some: string[]) {
  for (const words of some) await b.utters(words, brief(words)); // oxlint-disable-line no-await-in-loop -- said in turn
}

// The page waits a second for the rest of an order.
async function orders(b: VoiceBench, words: string) {
  await b.utters(words);
  await pass(b, 1000);
}

export const asked: Record<string, (b: VoiceBench) => Promise<unknown>> = {
  "words in doubt": b => b.utters("Merge ticket 234.", critical("234")),
  "words for another chat": async b => {
    await b.starts();
    await b.ends();
    b.desk.select("8");
    await b.settle();
    await b.written("Run the tests.");
    const arrival = b.stream.sent.find(m => m.kind === "speak" && m.text.startsWith("Now in"));
    await b.finishes(arrival?.kind === "speak" ? arrival.playbackId : "");
  },
  "a command in doubt": b => b.utters("Switch to the planning chat.", [{ words: "planning", reason: "unclear" }]),
  "which of several chats": b => b.utters("Open the slop chat."),
  "which chat of the list": b => b.utters("Switch chats."),
  "chats that come close": b => b.utters("Switch to the teas chat."),
  "no chat for that ticket": b => { b.tickets["240"] = "Tidy the logs"; return b.utters("Switch to the chat for ticket 240."); },
  "whether to send what is held": async b => { await holds(b, "Then.", "So."); await orders(b, "Send that."); },
  "whether to clear one that is held": async b => { await holds(b, "Then."); b.chat.update({ working: true, turn: "10" }); await orders(b, "Never mind."); },
  "whether to clear all that is held": async b => { await holds(b, "Then.", "So."); await orders(b, "Dismissed."); },
  "whether to cancel the turn": async b => {
    await b.utters("Fix it.");
    b.chat.update({ working: true, turn: "10" }, [said("10", "Fix it.")]);
    await b.utters("Cancel the turn.", [{ words: "Cancel", reason: "unclear" }]);
  },
};

export async function asksOf(b: VoiceBench, kind: string) {
  b.chat.add({ id: "8", title: "Slop Voice planning" });
  b.chat.add({ id: "9", title: "Slop Factory review", scope: { kind: "repository", target: "slop-factory" } });
  b.chat.add({ id: "10", title: "Tea" });
  b.chat.add({ id: "11", title: "Team" });
  await b.enter();
  await b.handsFree();
  await asked[kind](b);
  await heardOut(b);
  // Its last words can't be heard again by now.
  await pass(b, 1000);
}
