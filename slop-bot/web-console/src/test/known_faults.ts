import type { Doubt } from "@slop-factory/voice";
import { reply, type VoiceBench } from "./voice";
import { pass } from "./voice_clock";

// Something the Voice page still does that breaks a rule of its own.
export interface KnownFault {
  ticket: number;
  what: string;
  // Has it happen, and reports whether it did.
  happens: (b: VoiceBench) => Promise<boolean>;
}

const critical = (words: string): Doubt[] => [{ words, reason: "critical" }];
const madeUp: Doubt[] = [{ words: "", reason: "made_up" }];
const question = "You said: Merge ticket 230. There is no ticket 230. Is that right?";

async function handsFree(b: VoiceBench) {
  await b.enter();
  await b.handsFree();
}

// A question about something said hands-free is being read, and talked over.
async function talksOverQuestion(b: VoiceBench) {
  await handsFree(b);
  await b.utters("Merge ticket 230", critical("230"));
  b.sounds();
  await b.starts();
}

const isLost = ({ chat, state }: VoiceBench) =>
  !chat.sent.length && !state.held.length && !state.unsent.length && !state.notice && !state.question && !state.command;

// The one list of the rules that are known to be broken. A rule that is tested
// in every state may leave out only what is here, and whoever puts one right
// takes it off (known_faults.test.ts).
export const knownFaults: KnownFault[] = [
  {
    ticket: 472, what: "“Switch chats” shows the list, and asks nothing",
    happens: async b => {
      await handsFree(b);
      await b.utters("Switch chats.");
      return b.shown.includes("list") && !b.state.command && !b.announced.length;
    },
  },
  {
    ticket: 475, what: "asks two things at once",
    happens: async b => {
      await b.enter();
      b.chat.update({ working: true, turn: "12" });
      await b.handsFree();
      await b.starts();
      await b.ends();
      await b.goesOn();
      await b.written("Merge ticket 230", critical("230"));
      await b.ends();
      await b.written("Cancel the turn.", [{ words: "Cancel", reason: "unclear" }]);
      return !!b.state.question && !!b.state.doubtfulCancel;
    },
  },
  {
    ticket: 476, what: "reads out a question that was answered while the button was held",
    happens: async b => {
      await b.enter();
      await b.hold();
      b.desk.release();
      await b.hold();
      await b.written("Merge ticket 230", critical("230"));
      b.desk.forget(b.state.question!.key);
      b.desk.release();
      return !b.state.question && b.announced.includes(question);
    },
  },
  {
    ticket: 476, what: "goes on reading out a question that is answered meanwhile",
    happens: async b => {
      await b.enter();
      await b.say("Merge ticket 230", critical("230"));
      b.sounds();
      b.desk.forget(b.state.question!.key);
      await b.settle();
      return !b.state.question && b.state.speaking;
    },
  },
  {
    ticket: 477, what: "reads the old chat’s question again in the new one",
    happens: async b => {
      await talksOverQuestion(b);
      b.desk.select("8");
      await b.settle();
      return b.announced.filter(text => text === question).length === 2;
    },
  },
  {
    ticket: 478, what: "drops a command in doubt for the next one, without a word",
    happens: async b => {
      await handsFree(b);
      await b.starts();
      await b.ends();
      await b.goesOn();
      await b.written("How is it going?");
      await b.ends();
      await b.goesOn();
      await b.written("Open the chat for ticket 47.", critical("47"));
      await b.ends();
      await b.written("Which chat is this?");
      const { state } = b;
      return !state.command && !state.notice && !state.held.length && !b.shown.length && !b.announced.some(text => text.includes("47"));
    },
  },
  {
    ticket: 478, what: "loses what follows half a command when the user goes elsewhere",
    happens: async b => {
      await handsFree(b);
      await b.utters("Call this chat Garden.");
      await b.utters("Check the tests.");
      b.desk.select("8");
      await b.settle();
      await pass(b, 1000);
      return isLost(b);
    },
  },
  {
    ticket: 479, what: "loses what is said over a question that is gone when it is written down",
    happens: async b => {
      await talksOverQuestion(b);
      await b.ends();
      b.desk.forget(b.state.question!.key);
      await b.settle();
      await b.written("And test it.");
      return isLost(b);
    },
  },
  {
    ticket: 484, what: "loses a reply that waited for the button, once what was being said can’t be written down",
    happens: async b => {
      await b.enter();
      await b.say("Go.");
      await b.hold();
      b.chat.update({}, [reply("11", "10", "Done.")]);
      await b.isntWrittenDown();
      await b.settle();
      return b.state.talk === "off" && !b.spoken.includes("Done.") && !b.state.unspoken.length;
    },
  },
  {
    ticket: 485, what: "doesn’t hear “stop” over a question that is read behind the name of its chat",
    happens: async b => {
      await handsFree(b);
      await b.utters("Merge ticket 230", critical("230"));
      b.desk.select("8");
      await b.settle();
      b.desk.select("7");
      await b.settle();
      const [name, asked] = b.stream.sent.flatMap(m => m.kind === "speak" ? [m] : []).slice(-2);
      await b.finishes(name.playbackId);
      await b.settle();
      b.sounds();
      return asked.text === question && b.state.speaking && !b.isHeard();
    },
  },
  {
    ticket: 486, what: "forgets a reply that was held back, once an earlier one is heard",
    happens: async b => {
      await handsFree(b);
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
      b.sounds();
      await b.settle();
      return b.spoken.join() === "Done." && !b.state.unspoken.length;
    },
  },
  {
    ticket: 486, what: "loses “start” when an order about what is held follows it",
    happens: async b => {
      await handsFree(b);
      await b.utters("Bye.", madeUp);
      await b.starts();
      await b.ends();
      await b.goesOn();
      await b.written("Start.");
      await b.ends();
      await b.written("Dismiss that.");
      await pass(b, 1000);
      return ![...b.state.held, ...b.state.unsent].some(({ text }) => text === "Start.") && !b.chat.sent.length;
    },
  },
];
