import { expect, test } from "vitest";
import { findingsOf, type Measures, type Talked } from "./findings";

const heard = (levelDb: number, rest: Partial<Talked> = {}): Talked => ({ became: "sent", levelDb, tookMs: 1800, silent: false, score: { words: 11, wrong: 1 }, ...rest });
const well: Measures = {
  listen: "smooth", usual: heard(-20), soft: heard(-27), far: heard(-26), silence: { sent: 0, held: 0, levels: [] }, other: { sent: 0, held: 2, levels: [] },
  stop: { worked: true, misses: 0 }, switch: true,
};
const says = (measures: Measures, sensitivity: Parameters<typeof findingsOf>[1] = "normal") =>
  findingsOf(measures, sensitivity).filter(({ good }) => !good).map(({ step, says: words, offer }) => [step, words.split(/[.:,]/)[0], offer]);

test("a setup that works has nothing to improve, and a check that was skipped says nothing", () => {
  expect(says(well)).toEqual([]);
  expect(findingsOf(well, "normal")).toHaveLength(9);
  expect(findingsOf({}, "normal")).toEqual([]);
});

test.each<[string, Measures, string, string]>([
  ["the user heard nothing", { listen: "nothing" }, "listen", "The page played a reply"],
  ["the page played nothing", { listen: "silent" }, "listen", "A reply stayed silent"],
  ["only an answer was silent", { listen: "smooth", soft: heard(-27, { silent: true }) }, "listen", "A reply stayed silent"],
  ["speech was broken up", { listen: "broken" }, "listen", "Speech was broken up"],
  ["nothing was heard", { usual: { became: "nothing", silent: false } }, "usual", "You weren’t heard at all"],
  ["the microphone is quiet", { usual: heard(-36) }, "usual", "Your microphone is quiet"],
  ["words are misheard", { usual: heard(-20, { score: { words: 11, wrong: 3 } }) }, "usual", "3 of 11 words were misheard"],
  ["soft speech isn’t heard", { soft: { became: "nothing", silent: false } }, "soft", "Softly"],
  ["distant speech is kept back", { far: heard(-33, { became: "held" }) }, "far", "From further away"],
  ["answers are slow", { usual: heard(-20, { tookMs: 4100 }) }, "usual", "Voice adds about 4"],
  ["a noise is sent", { silence: { sent: 1, held: 0, levels: [-20] } }, "silence", "A noise was taken for you"],
  ["switching doesn’t work", { switch: false }, "switch", "Switching chats by voice didn’t work"],
])("says what to do if %s", (_, measures, step, words) => {
  expect(says(measures)).toEqual([[step, words, undefined]]);
});

test("just loud enough, or a miss before a stop that worked, is no fault", () => {
  expect(says({ usual: heard(-35), stop: { worked: true, misses: 1 } })).toEqual([]);
});

const noStop = { stop: { worked: false, misses: 2 } };
test.each<[Parameters<typeof findingsOf>[1], number, string | undefined]>([
  ["off", -20, "normal"],
  ["low", -31, "normal"], ["low", -30, undefined],
  ["normal", -36, "high"], ["normal", -35, undefined],
  ["high", -60, undefined],
])("at %s and %d dB, offers what would let a stop be heard: %s", (sensitivity, level, offer) => {
  expect(findingsOf({ usual: heard(level), ...noStop }, sensitivity).find(({ step }) => step === "stop")).toMatchObject({ good: false, offer });
});

const other = (level: number) => ({ ...well, soft: undefined, far: undefined, other: { sent: 1, held: 0, levels: [level] } });

test("offers low only if it would have kept the other talk back", () => {
  expect(says(other(-29))).toEqual([["other", "Somebody else was taken for you", "low"]]);
  expect(says(other(-28))).toEqual([["other", "Somebody else was taken for you", undefined]]);
  expect(says(other(-29), "low")[0][2]).toBeUndefined();
  // They would then be too quiet themselves.
  expect(says({ ...other(-41), usual: heard(-32) })[0][2]).toBeUndefined();
});

test("offers one setting at most, for being heard first", () => {
  const offers = findingsOf({ usual: heard(-29), other: { sent: 1, held: 0, levels: [-38] }, ...noStop }, "off").map(({ step, offer }) => [step, offer]);
  expect(offers.filter(([, offer]) => offer)).toEqual([["stop", "normal"]]);
});
