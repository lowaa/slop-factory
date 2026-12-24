import { readFileSync } from "node:fs";
import { create } from "@bufbuild/protobuf";
import { JobFailureSchema, ModelOutcomeSchema, ModelResult } from "@slop-factory/voice/admin";
import { describe, expect, it } from "vitest";
import { configuration, proposed } from "../test/voice_service";
import { changesOf, leaving } from "./changes";
import { destinationWords, jobFailure, memory, outcomeWords, reasonWords, size } from "./words";

const doc = (path: string) => readFileSync(new URL("../../../../slop-voice/" + path, import.meta.url), "utf8");

// The codes in the first column of the table that starts with this heading.
function codes(text: string, heading: string) {
  const table = text.slice(text.indexOf(heading)).split("\n\n")[0];
  const found = table.split("\n").slice(2).flatMap(row => row.split("|")[1].match(/[a-z_]+/g) ?? []);
  expect(found.length).toBeGreaterThan(3);
  return found;
}

describe("words for Slop Voice's codes", () => {
  it("has them for every failure in the contract", () => {
    const contract = doc("docs/administration.md");
    for (const failure of codes(contract, "| `ModelOutcome.failure`")) {
      expect(outcomeWords(create(ModelOutcomeSchema, { result: ModelResult.FAILED, failure })), failure).not.toContain("(");
    }
    for (const code of codes(contract, "| `JobFailure.code`")) expect(jobFailure(create(JobFailureSchema, { code })), code).not.toContain("(");
  });

  it("has them for every reason a provider can fail", () => {
    for (const reason of codes(doc("README.md"), "| Reason |")) expect(reasonWords(reason), reason).not.toBe(reason);
  });

  it("shows a code from a newer Slop Voice as it is", () => {
    expect(outcomeWords(create(ModelOutcomeSchema, { result: ModelResult.FAILED, failure: "new_one" }))).toBe("failed (new_one)");
    expect(outcomeWords(create(ModelOutcomeSchema, { result: 99 as ModelResult }))).toMatch(/doesn’t know/);
    expect(reasonWords("new_one")).toBe("new_one");
  });
});

describe("where data goes", () => {
  it.each([
    ["synthesis", { offHost: false, host: "" }, "Runs in Slop Voice. Nothing leaves its machine"],
    ["synthesis", { offHost: false, host: "127.0.0.1:8000" }, "Stays on Slop Voice’s machine, at 127.0.0.1:8000"],
    ["synthesis", { offHost: true, host: "speech.example.test" }, "The words to be spoken go to speech.example.test"],
    ["synthesis", { offHost: true, host: "127.0.0.1:8000" }, "The words to be spoken go through 127.0.0.1:8000 on Slop Voice’s machine to a service elsewhere"],
  ])("%s %o", (kind, to, want) => {
    expect(destinationWords(kind, to as never)).toBe(want);
  });

  it("names only the profiles in use", () => {
    expect(leaving(proposed).map(({ profile }) => profile.name)).toEqual(["studio"]);
    const unused = { ...configuration, kinds: configuration.kinds.map(kind => ({ ...kind, offered: [] })) };
    expect(leaving(unused)).toEqual([]);
  });
});

it("tells what a file would change", () => {
  expect(changesOf(configuration, configuration)).toEqual([]);
  expect(changesOf(configuration, proposed)).toEqual(["Speaking: kokoro → studio", "Speaking, offered: none"]);
  const [ears, voice, ...rest] = configuration.kinds;
  const other = {
    ...configuration, localOnly: true, vocabularyCount: 4, defaults: undefined,
    kinds: [{ ...ears, profiles: [{ ...ears.profiles[0], device: "cpu" }] }, { ...voice, profiles: [voice.profiles[0], { ...voice.profiles[1], name: "other" }] }, ...rest],
  };
  expect(changesOf(configuration, other)).toEqual([
    "Writing down: whisper changed", "Speaking: new profile other", "Speaking: studio removed", "Local only: turned on", "Names and terms: 3 → 4", "Voice defaults changed",
  ]);
});

it("writes sizes as the command line does", () => {
  expect([1n, 375_000_000n, 1_624_555_275n].map(size)).toEqual(["1 kB", "375 MB", "1.6 GB"]);
  expect(memory(17_095_983_104n)).toBe("15.9 GiB");
});
