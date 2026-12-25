// Has the page's own rule hold back what TestAccuracyOfAVoiceFurtherAway heard:
//
//     node --experimental-strip-types slop-voice/accuracy/distance.ts DIRECTORY
import { readFileSync } from "node:fs";
import { join } from "node:path";
import { UsualLevel } from "../../js-components/voice/src/usual_level.ts";

type Utterance = { Conversation: string; Below: number; ByUser: boolean; Level: number };

const all: Utterance[] = JSON.parse(readFileSync(join(process.argv[2], "levels.json"), "utf8"));
for (const sensitivity of ["normal", "low"] as const) {
  const usual = new Map<string, UsualLevel>();
  const counts = new Map<string, { sent: number; held: number }>();
  for (const { Conversation, Below, ByUser, Level } of all) {
    const level = usual.get(Conversation) ?? new UsualLevel();
    usual.set(Conversation, level);
    const distant = level.isDistant(Level, sensitivity);
    if (!distant) level.add(Level);
    const who = `${Below} dB below, ${ByUser ? "the user" : "the other"}`;
    const count = counts.get(who) ?? { sent: 0, held: 0 };
    count[distant ? "held" : "sent"]++;
    counts.set(who, count);
  }
  console.log(sensitivity);
  for (const [who, { sent, held }] of [...counts].toSorted(([a], [b]) => a.localeCompare(b))) console.log(`  ${who}: ${held} of ${sent + held} held back`);
}
