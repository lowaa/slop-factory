import type { Choice, Choices } from "@slop-factory/voice";

const choice = (kind: string, name: string, more: Partial<Choice> = {}): Choice =>
  ({ kind, name, model: name + "-1", selected: false, state: "ready", reason: "", voices: [], pronounces: false, inShort: "", ...more });

const cloud = (kind: string, host = "cloud.example") => ({ host, relayed: false, consent: `${kind}>${host}` });

// What a Slop Voice offers that has a service of each sort on its own
// machine, and one elsewhere to choose instead.
export const offered = (change: (choices: Choice[]) => Choice[] = all => all): Choices => ({
  choices: change([
    choice("transcription", "whisper", { selected: true }),
    choice("transcription", "cloud-ears", { destination: cloud("transcription") }),
    choice("synthesis", "kokoro", { selected: true, voices: ["heart", "michael"], pronounces: true }),
    choice("synthesis", "cloud-voice", { voices: ["alloy", "verse"], destination: cloud("synthesis") }),
    choice("summary", "local-model", { selected: true }),
  ]),
  defaults: { options: { preset: "concise" } },
});

export const changing = (name: string, change: Partial<Choice>) => (all: Choice[]) => all.map(one => one.name === name ? { ...one, ...change } : one);
export const cloudSummary = changing("local-model", { destination: cloud("summary", "models.example") });
