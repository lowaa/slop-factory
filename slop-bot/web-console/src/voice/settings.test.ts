import { expect, it } from "vitest";
import { MemoryStore } from "@slop-factory/storage";
import { quietAt, untilNextMinute } from "./quiet_hours";
import { overridesIn, settingsOf, validQuietHours } from "./settings";
import { SettingsStore } from "./settings_store";
import { namesIn, validSound, validWord } from "./names_and_sounds";

const at = (hour: number, minute = 0) => new Date(2026, 0, 1, hour, minute);

it.each([
  ["22:00-07:00", [[21, 59, false], [22, 0, true], [23, 59, true], [0, 0, true], [6, 59, true], [7, 0, false], [12, 0, false]]],
  ["13:00-14:30", [[12, 59, false], [13, 0, true], [14, 29, true], [14, 30, false], [0, 0, false]]],
] as const)("knows whether %s is quiet", (hours, times) => {
  for (const [hour, minute, quiet] of times) expect(!!quietAt(hours, at(hour, minute)), `${hour}:${minute}`).toBe(quiet);
});

it("says when quiet hours end, and that none are never quiet", () => {
  expect(quietAt("22:00-07:00", at(23))).toEqual({ until: "07:00" });
  expect(quietAt("", at(23))).toBeUndefined();
  expect(untilNextMinute(new Date(2026, 0, 1, 12, 0, 59, 500))).toBe(500);
});

it.each([["22:00-07:00", true], ["", true], ["22:00-22:00", false], ["24:00-07:00", false], ["22:00-", false], ["9:00-10:00", false]])("takes %j for quiet hours: %s", (hours, valid) => {
  expect(validQuietHours(hours)).toBe(valid);
});

it("puts the user's changes over Slop Voice's defaults, over the page's", () => {
  const defaults = { options: { preset: "coach" as const, tone: undefined }, rate: 1.25, progress: undefined };
  expect(settingsOf({ rate: 1.5 }, defaults)).toMatchObject({ preset: "coach", tone: "neutral", rate: 1.5, progress: "some" });
});

it("keeps what still makes sense of something stored", () => {
  const stored = {
    preset: "coach", tone: "sarcastic", rate: 9, progress: "all", quietHours: "7-8", names: ["Ana", 3], voices: { a: "b" },
    pronunciations: { a: 1 }, sensitivity: "low", signals: "no", later: true, toString: "x", transcription: "whisper",
  };
  expect(overridesIn(stored)).toEqual({ preset: "coach", progress: "all", voices: { a: "b" }, sensitivity: "low", transcription: "whisper" });
  expect(overridesIn(null)).toEqual({});
});

it("reads names as they are typed", () => {
  expect(namesIn(" Ana \n\nAna\nTailscale")).toEqual({ names: ["Ana", "Tailscale"], unusable: [] });
  expect(namesIn(Array.from({ length: 30 }, (_, i) => "n" + i).join("\n")).names).toHaveLength(20);
});

it("leaves out the names that Slop Voice would refuse", () => {
  const good = ["Zoë", "o’Brien-Smith", "go_server.kit", "one two three four", "x".repeat(40), "e\u0301"];
  const bad = ["Ana,", "a/b", "one two three four five", "x".repeat(41), "say: yes", "a\tb"];
  expect(namesIn([...good, ...bad].join("\n"))).toEqual({ names: [...good.slice(0, -1), "é"], unusable: bad });
});

it("takes only pronunciations that Slop Voice would", () => {
  expect(["nginx", "C++", "é".repeat(32)].filter(word => !validWord(word))).toEqual([]);
  expect(["", "two words", "a\u0007", "é".repeat(33)].filter(validWord)).toEqual([]);
  expect(["engine x", "o'clock", "e-mail", "/kjˈuːb/"].filter(sound => !validSound(sound))).toEqual([]);
  expect(["", "k8s", "two  spaces", "café", "/ /", "//", "/k8/", "/kj", "x".repeat(201)].filter(validSound)).toEqual([]);
});

it("drops stored names and pronunciations that Slop Voice would refuse", () => {
  expect(overridesIn({ names: ["Ana,"], pronunciations: { k8s: "k8s" }, rate: 1.5 })).toEqual({ rate: 1.5 });
  const good = { names: ["Ana"], pronunciations: { k8s: "kates" } };
  expect(overridesIn(good)).toEqual(good);
});

it("keeps each conversation's settings apart, and the last 200", () => {
  const kept = new MemoryStore();
  const store = new SettingsStore(kept);
  store.change("7", { preset: "coach" });
  store.change("8", { rate: 1.5 });
  store.change("7", { tone: "formal" });
  const later = new SettingsStore(kept);
  expect([later.of("7"), later.of("8"), later.of("9")]).toEqual([{ preset: "coach", tone: "formal" }, { rate: 1.5 }, {}]);
  store.reset("7");
  expect([later.of("7"), later.of("8")]).toEqual([{}, { rate: 1.5 }]);
  for (let i = 100; i < 300; i++) store.change(String(i), { rate: 2 });
  expect(later.of("8")).toEqual({});
  expect(later.of("100")).toEqual({ rate: 2 });
});

it("survives storage that something else wrote", () => {
  const kept = new MemoryStore();
  kept.set("slop-bot.voice.conversations", '[["7",{"rate":1.5}],3,["8"]]');
  kept.set("slop-bot.voice.consents", '{"a":1}');
  const store = new SettingsStore(kept);
  expect([store.of("7"), store.of("8"), store.consents()]).toEqual([{ rate: 1.5 }, {}, []]);
  kept.set("slop-bot.voice.conversations", "nonsense");
  expect(store.of("7")).toEqual({});
});
