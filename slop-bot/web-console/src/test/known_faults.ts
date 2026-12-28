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

const madeUp: Doubt[] = [{ words: "", reason: "made_up" }];

async function handsFree(b: VoiceBench) {
  await b.enter();
  await b.handsFree();
}

// The one list of the rules that are known to be broken. A rule that is tested
// in every state may leave out only what is here, and whoever puts one right
// takes it off (known_faults.test.ts).
export const knownFaults: KnownFault[] = [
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
