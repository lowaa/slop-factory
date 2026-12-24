import { expect, test } from "vitest";
import { observed, percentile, samples, score } from "./scores.ts";

test("counts wrong words, not fillers, case or punctuation", () => {
  expect(score(["Merge it, then tell me."], "um merge it then tell me")).toEqual({ words: 5, wrong: 0 });
  expect(score(["one two three"], "one three")).toEqual({ words: 3, wrong: 1 });
  expect(score(["one two"], "one too many")).toEqual({ words: 2, wrong: 2 });
  expect(score(["open the door"], "")).toEqual({ words: 3, wrong: 3 });
});

test("takes the nearest way to write what was said", () => {
  expect(score(["ticket two four four", "ticket 244"], "Ticket 244.")).toEqual({ words: 2, wrong: 0 });
});

test("a percentile is one of the values, and the last one for few", () => {
  const hundred = Array.from({ length: 100 }, (_, i) => 100 - i);
  expect(percentile(hundred, 95)).toBe(95);
  expect(percentile(hundred, 50)).toBe(50);
  expect(percentile([3, 1, 2], 95)).toBe(3);
});

const scrape = (sum: number, count: number, other: number) => samples([
  "# HELP slop_voice_server_summary_seconds x",
  `slop_voice_server_summary_seconds_sum ${sum}`, `slop_voice_server_summary_seconds_count ${count}`,
  `slop_voice_browser_overhead_seconds_sum{input="hands_free"} ${other}`, `slop_voice_browser_overhead_seconds_count{input="hands_free"} ${other}`,
].join("\n"));

test("finds the one value a histogram gained", () => {
  expect(observed(scrape(1, 1, 2), scrape(1.25, 2, 3))).toEqual({ server_summary: 250, browser_overhead: 1000 });
  expect(observed(scrape(1, 1, 2), scrape(3, 3, 2))).toEqual({});
});
