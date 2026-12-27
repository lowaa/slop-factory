import { expect, test } from "vitest";
import { score } from "./score";

test("counts wrong words, not fillers, case or punctuation", () => {
  expect(score(["Merge it, then tell me."], "um merge it then tell me")).toEqual({ words: 5, wrong: 0 });
  expect(score(["one two three"], "one three")).toEqual({ words: 3, wrong: 1 });
  expect(score(["one two"], "one too many")).toEqual({ words: 2, wrong: 2 });
  expect(score(["open the door"], "")).toEqual({ words: 3, wrong: 3 });
});

test("counts a sentence that others talked before and after", () => {
  const heard = "They have been great. Merge it, then sell me. See you next week.";
  expect(score(["Merge it, then tell me."], heard, true)).toEqual({ words: 5, wrong: 1 });
  expect(score(["Merge it, then tell me."], "They have been great.", true)).toEqual({ words: 5, wrong: 5 });
});

test("takes the nearest way to write what was said", () => {
  expect(score(["ticket two four four", "ticket 244"], "Ticket 244.")).toEqual({ words: 2, wrong: 0 });
});
