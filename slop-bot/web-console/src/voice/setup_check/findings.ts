import { UsualLevel, type Sensitivity } from "@slop-factory/voice";
import type { Score } from "./score";
import type { Step } from "./steps";

// What the check measured: counts, times and loudness, and never a word.

export interface Talked {
  // What the page did with it. asked: it wasn't sure, and asked first. held: it
  // kept it back, as somebody else's.
  became: "sent" | "asked" | "held" | "nothing";
  levelDb?: number;
  // From the last word to the answer's first, without the agent's part.
  tookMs?: number;
  score?: Score;
  // The answer never sounded.
  silent: boolean;
}

export interface Overheard {
  sent: number;
  held: number;
  // How loud those that were sent are.
  levels: number[];
}

export interface Measures {
  // broken and nothing are the user's word. silent: the page played nothing.
  listen?: "smooth" | "broken" | "nothing" | "silent";
  usual?: Talked;
  soft?: Talked;
  far?: Talked;
  silence?: Overheard;
  other?: Overheard;
  stop?: { worked: boolean; misses: number };
  switch?: boolean;
}

export interface Finding {
  step: Step["name"];
  good: boolean;
  says: string;
  // The setting for talking over a reply that would help.
  offer?: Sensitivity;
}

// How loud someone has to be to be heard over a reply (slop-voice/README.md,
// "Talking over a reply").
const heardOver: Record<Exclude<Sensitivity, "off">, number> = { low: -34, normal: -39, high: -48 };
// Nearer to that than this, a "stop" is missed more often: at normal sensitivity
// from -35 dB (slop-voice/accuracy/README.md).
const ROOM_DB = 4;
// Well over the 2.5 s that nearly every turn is to stay within.
const SLOW_MS = 4000;
const WRONG_SHARE = 0.25;

const louder: Partial<Record<Sensitivity, Sensitivity>> = { off: "normal", low: "normal", normal: "high" };

const isQuiet = (levelDb: number | undefined, sensitivity: Exclude<Sensitivity, "off">) => levelDb !== undefined && levelDb < heardOver[sensitivity] + ROOM_DB;

const talks = ({ usual, soft, far }: Measures) => [usual, soft, far].filter(one => one !== undefined);

function sound({ listen, ...measures }: Measures): Finding | undefined {
  const step = "listen";
  if (listen === "nothing") return { step, good: false, says: "The page played a reply, and you heard nothing. Turn up the volume for media, switch silent mode off, and see whether the sound goes to a headset or another speaker." };
  if (listen === "silent" || talks(measures).some(({ silent }) => silent)) return { step, good: false, says: "A reply stayed silent: no sound of it reached this page. Reload the page and check again. If it stays silent, Slop Voice’s speaking service needs a look." };
  if (listen === "broken") return { step, good: false, says: "Speech was broken up. Move closer to the Wi-Fi, close what else is busy on this device, and check again." };
  return listen && { step, good: true, says: "Replies sound smooth." };
}

function voice({ usual }: Measures): Finding | undefined {
  if (!usual) return undefined;
  const step = "usual";
  const { became, levelDb, score } = usual;
  if (became === "nothing") return { step, good: false, says: "You weren’t heard at all. See that the browser uses the right microphone, that nothing covers it, and that no other app has it." };
  if (isQuiet(levelDb, "normal")) return { step, good: false, says: "Your microphone is quiet. Move closer to it, or turn it up in the system’s settings." };
  if (score && score.wrong > score.words * WRONG_SHARE) return { step, good: false, says: `${score.wrong} of ${score.words} words were misheard. Move closer to the microphone, and talk at your usual pace.` };
  return { step, good: true, says: "You are heard well." };
}

function quieter(step: "soft" | "far", talked: Talked | undefined): Finding | undefined {
  if (!talked) return undefined;
  const how = step === "soft" ? "Softly" : "From further away";
  switch (talked.became) {
    case "nothing": return { step, good: false, says: `${how}, you weren’t heard. ${step === "soft" ? "Speak up a little" : "Stay closer to the microphone"}.` };
    case "held": return { step, good: false, says: `${how}, you were taken for somebody else, as that was much quieter than before. Keep about as loud all the time. What is kept back can still be sent with a tap.` };
    default: return { step, good: true, says: `${how}, you are still heard.` };
  }
}

function speed(measures: Measures): Finding | undefined {
  const took = talks(measures).flatMap(({ tookMs }) => tookMs ?? []).toSorted((a, b) => a - b);
  if (!took.length) return undefined;
  const middle = took[Math.floor(took.length / 2)];
  const says = `Voice adds about ${(middle / 1000).toFixed(1)} s to each answer.`;
  return middle > SLOW_MS ? { step: "usual", good: false, says: says + " That is slow: the machine that Slop Voice runs on may be busy." } : { step: "usual", good: true, says };
}

// tellsApart reports whether the other talk would have been kept back at low
// sensitivity, by how loud the user was, and the user still be heard at it.
function tellsApart(measures: Measures, levels: number[]) {
  const usual = new UsualLevel();
  for (const { became, levelDb } of talks(measures)) if (levelDb !== undefined && became !== "held") usual.add(levelDb);
  return levels.length > 0 && levels.every(level => usual.isDistant(level, "low")) && !isQuiet(measures.usual?.levelDb, "low");
}

function overheard(measures: Measures, step: "silence" | "other", sensitivity: Sensitivity): Finding | undefined {
  const heard = measures[step];
  if (!heard) return undefined;
  const silence = step === "silence";
  if (!heard.sent) return { step, good: true, says: silence ? "Nothing is sent when you say nothing." : "Other people’s talk isn’t sent." };
  const offer = !silence && (sensitivity === "normal" || sensitivity === "high") && tellsApart(measures, heard.levels) ? "low" : undefined;
  const times = heard.sent === 1 ? "once" : `${heard.sent} times`;
  return { step, good: false, offer, says: silence ? `A noise was taken for you, ${times}. Mute the microphone while you aren’t talking, or find a quieter place.`
    : `Somebody else was taken for you, ${times}. Keep further from them and closer to the microphone, or mute it while you aren’t talking.` };
}

function stopping({ stop, usual }: Measures, sensitivity: Sensitivity): Finding | undefined {
  if (!stop) return undefined;
  const step = "stop";
  if (stop.worked) return { step, good: true, says: stop.misses ? "“Stop” worked, but not at once. About one in ten is missed: just say it again." : "“Stop” silences a reply." };
  const offer = sensitivity === "off" || isQuiet(usual?.levelDb, sensitivity) ? louder[sensitivity] : undefined;
  if (sensitivity === "off") return { step, good: false, offer, says: "“Stop” does nothing, as interrupting a reply by talking is turned off." };
  return { step, good: false, offer, says: offer ? "“Stop” didn’t silence the reply: your voice is quiet beside it." : "“Stop” didn’t silence the reply. Say “stop talking”, or tap the Stop speaking button." };
}

function switching(measures: Measures): Finding | undefined {
  if (measures.switch === undefined) return undefined;
  return { step: "switch", good: measures.switch, says: measures.switch ? "You can switch chats by voice." : "Switching chats by voice didn’t work. Say the whole of “Switch to the … chat” without a pause, or tap the chat’s name." };
}

// findingsOf is what the user can do about each thing that was checked. At most
// one offers a setting, as there is only one that helps.
export function findingsOf(measures: Measures, sensitivity: Sensitivity): Finding[] {
  const all = [
    sound(measures), voice(measures), quieter("soft", measures.soft), quieter("far", measures.far), speed(measures),
    overheard(measures, "silence", sensitivity), overheard(measures, "other", sensitivity), stopping(measures, sensitivity), switching(measures),
  ].filter(one => one !== undefined);
  // Lower and higher at once is no help. To be heard comes first.
  const first = all.findLast(({ offer }) => offer);
  for (const one of all) if (one !== first) one.offer = undefined;
  return all;
}
