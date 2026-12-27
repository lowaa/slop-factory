import { readFileSync } from "node:fs";
import type { TurnTiming } from "../../src/voice/turn_times.ts";
import { percentile, samples, type Utterance } from "./scores.ts";

// Prints what a run measured, as Markdown: report.ts RESULTS...
interface Turn {
  kind: "turn";
  over?: boolean;
  spoke?: boolean;
  prompts?: number;
  silentAfter?: number;
  seenOverheadMs?: number;
  toneMs?: number;
  wordsMs?: number;
  turn?: TurnTiming;
  server: Record<string, number>;
}
interface Step {
  kind: "step";
  part: string;
  i: number;
  name: string;
  seconds: number;
  choice?: string;
  chat?: string;
  sends: number;
  spoken?: number;
  talkedOver?: boolean;
  missed?: number;
  questions: number;
  sent: Record<"own" | "other", number>;
  held: Record<"own" | "other", number>;
  words?: number;
  wrong?: number;
  utterances: Utterance[];
}
type Result = Turn | Step | ({ kind: "microphone" } & Record<string, unknown>) | { kind: "read"; set: string; words: number; wrong: number; turns: number } | { kind: "interruptions"; silentAfterMs: number[] }
  | { kind: "totals"; totals: Record<string, number> };

const results: Result[] = process.argv.slice(2).flatMap(f => readFileSync(f, "utf8").trim().split("\n").map(l => JSON.parse(l)));
const turns = results.filter(r => r.kind === "turn");
const totals = results.filter(r => r.kind === "totals").map(r => r.totals);

function grouped<T>(all: T[], by: (one: T) => string) {
  const groups = new Map<string, T[]>();
  for (const one of all) groups.set(by(one), [...groups.get(by(one)) ?? [], one]);
  return [...groups];
}

function row(name: string, target: number | undefined, values: (number | undefined)[]) {
  const known = values.filter(v => v !== undefined);
  if (!known.length) return;
  const [half, most, worst] = [50, 95, 100].map(p => Math.round(percentile(known, p)));
  const within = target ? `${known.filter(v => v <= target).length} of ${known.length}` : `${known.length} in all`;
  const verdict = target ? most <= target ? "pass" : "fail" : "";
  console.log(`| ${name} | ${target ?? "none"} | ${half} | ${most} | ${worst} | ${within} | ${verdict} |`);
}

const server = (stage: string) => turns.map(t => t.server[stage]);
const spoken = turns.filter(t => t.turn?.outcome === "spoken");
console.log("| ms | target | half within | 95% within | slowest | within target | |\n| --- | --- | --- | --- | --- | --- | --- |");
row("last sound to end of turn", 500, server("server_turn_detection"));
row("end of turn to transcript", 300, server("server_transcription"));
row("summary of a reply", 1000, server("server_summary"));
row("synthesis to first sound", 300, server("browser_synthesis_to_audio"));
row("whole turn", 2500, spoken.map(t => t.turn!.overheadMs));
row("whole turn, stretch", 1500, spoken.map(t => t.turn!.overheadMs));
row("whole turn, by the driver's clock", 2500, spoken.map(t => t.seenOverheadMs));
row("sent to the tone", undefined, turns.map(t => t.toneMs));
row("sent to the first words", undefined, turns.map(t => t.wordsMs));
row("reply to its first sound, words before it", undefined, turns.filter(t => t.wordsMs !== undefined).map(t => t.turn?.replyToAudioMs));
row("talked over, first sound to silence", undefined, turns.filter(t => t.over).map(t => t.silentAfter));
row("talked over, detection to silence", 200, results.flatMap(r => r.kind === "interruptions" ? r.silentAfterMs : []));

const outcomes = grouped(turns, t => t.turn?.outcome ?? "no turn");
console.log("\n" + outcomes.map(([name, of]) => `${name}: ${of.length}`).join(", ") + `, clips that became several prompts: ${turns.filter(t => (t.prompts ?? 0) > 1).length}`);

// The metrics have every turn, and a bucket ends at each target.
console.log("\nBy /metrics, all turns:");
for (const [name, target] of [["server_turn_detection", 0.5], ["server_transcription", 0.3], ["server_summary", 1], ["browser_synthesis_to_audio", 0.3], ["browser_overhead", 2.5]] as const) {
  const sum = (part: string, le = "") => totals.reduce((all, of) => all + [...samples(Object.entries(of).map(e => e.join(" ")).join("\n"))]
    .filter(([series]) => series.startsWith(`slop_voice_${name}_seconds_${part}`) && series.includes(le)).reduce((n, [, v]) => n + v, 0), 0);
  console.log(`- ${name}: ${sum("bucket", `le="${target}"`)} of ${sum("count")} within ${target} s`);
}

for (const [set, of] of grouped(results.filter(r => r.kind === "read"), r => r.set)) {
  const [words, wrong] = [of.reduce((n, r) => n + r.words, 0), of.reduce((n, r) => n + r.wrong, 0)];
  console.log(`\nRead aloud, ${set}: ${(100 * wrong / words).toFixed(1)}% of ${words} words wrong, ${of.filter(r => r.turns !== 1).length} of ${of.length} sentences weren't one turn`);
}

const steps = results.filter(r => r.kind === "step");
if (steps.length) {
  // own is of the sentence that was to be said, other isn't.
  console.log("\n| part | step | s | sent, own | sent, other | held, own | held, other | Send taps | asked | replies spoken | talked over | words wrong | dB | then |\n|" + " --- |".repeat(14));
  for (const s of steps) {
    console.log(`| ${[s.part, `${s.i + 1} ${s.name}`, s.seconds, s.sent.own, s.sent.other, s.held.own, s.held.other, s.sends, s.questions, s.spoken ?? "", s.talkedOver === undefined ? "" : `${s.talkedOver ? "yes" : "no"}${s.missed ? `, missed ${s.missed}` : ""}`,
      s.words === undefined ? "" : `${s.wrong} of ${s.words}`, s.utterances.map(u => u.levelDb).join(" "), s.choice ?? s.chat ?? ""].join(" | ")} |`);
  }
}
for (const { kind, ...applied } of results.filter(r => r.kind === "microphone")) console.log(`\n${kind}: ${JSON.stringify(applied)}`);
