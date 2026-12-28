import type { Doubt } from "@slop-factory/voice";
import { reply, type VoiceBench } from "./voice";

// Something the Voice page still does that breaks a rule of its own.
export interface KnownFault {
  ticket: number;
  what: string;
  // Has it happen, and reports whether it did.
  happens: (b: VoiceBench) => Promise<boolean>;
}

const critical = (words: string): Doubt[] => [{ words, reason: "critical" }];
const question = "You said: Merge ticket 230. There is no ticket 230. Is that right?";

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
];
