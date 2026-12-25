import { describe, expect, it } from "vitest";
import { inParts } from "./wording";

const bytes = (text: string) => new TextEncoder().encode(text).length;

describe("inParts", () => {
  it("leaves what fits alone", () => {
    expect(inParts("You said: fix it. Is that right?")).toEqual(["You said: fix it. Is that right?"]);
  });

  it("cuts at the ends of sentences, and keeps all of the words", () => {
    const text = "You said: " + "Fix the flaky test in the merge guard. ".repeat(8) + "Is that right?";
    const parts = inParts(text);
    expect(parts.length).toBeGreaterThan(1);
    expect(parts.every(part => bytes(part) <= 190)).toBe(true);
    expect(parts.every(part => /[.?]$/.test(part))).toBe(true);
    expect(parts.join(" ")).toBe(text);
  });

  it("cuts a sentence too long for one part between words, counting bytes", () => {
    const text = "Déjà vu again and again ".repeat(15).trim() + ".";
    const parts = inParts(text, 60);
    expect(parts.every(part => bytes(part) <= 60)).toBe(true);
    expect(parts.join(" ")).toBe(text);
  });

  it("cuts a word that is longer than a part", () => {
    expect(inParts("x".repeat(25), 10)).toEqual(["x".repeat(10), "x".repeat(10), "x".repeat(5)]);
  });
});
