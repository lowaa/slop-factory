import { expect, it } from "vitest";
import { UsualLevel } from "./usual_level.ts";

function heard(...levels: number[]) {
  const usual = new UsualLevel();
  for (const level of levels) usual.add(level);
  return usual;
}

it("takes the first voice for the user's", () => {
  expect(heard().isDistant(-60, "low")).toBe(false);
});

it("tells a voice that is much quieter, and sooner in a noisy place", () => {
  const usual = heard(-26, -24, -28);
  expect(usual.isDistant(-33, "normal")).toBe(false);
  expect(usual.isDistant(-33, "low")).toBe(true);
  expect(usual.isDistant(-38, "normal")).toBe(true);
  expect(usual.isDistant(-10, "low")).toBe(false);
});

it("goes by the louder ones, once a video was heard before the user", () => {
  expect(heard(-45, -45, -24, -25).isDistant(-45, "normal")).toBe(true);
});

it("follows the user, slowly by itself and at once when told", () => {
  const usual = heard(-20, ...Array.from({ length: 9 }, () => -29));
  expect(usual.isDistant(-38, "normal")).toBe(false);
  usual.reset(-45);
  expect(usual.isDistant(-50, "normal")).toBe(false);
});

it("takes a sound for a scrap only if it is both short and quieter", () => {
  const usual = heard(-15, -16, -14);
  expect(usual.isScrap(256, -21)).toBe(true);
  expect(usual.isScrap(288, -21)).toBe(false);
  expect(usual.isScrap(160, -19)).toBe(false);
  expect(heard().isScrap(128, -60)).toBe(false);
});
