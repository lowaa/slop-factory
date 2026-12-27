import type { Choices, ProgressFrequency, Sensitivity, SpeechOptions } from "@slop-factory/voice";
import { mostNames, mostPronunciations, validName, validSound, validWord } from "./names_and_sounds";

// What a user can set of one conversation.
export interface VoiceSettings {
  preset: NonNullable<SpeechOptions["preset"]>;
  verbosity: NonNullable<SpeechOptions["verbosity"]>;
  tone: NonNullable<SpeechOptions["tone"]>;
  code: NonNullable<SpeechOptions["code"]>;
  rate: number;
  progress: ProgressFrequency;
  // Whether the user hears that what they said was sent, and is worked on.
  signals: boolean;
  sensitivity: Sensitivity;
  // Such as "22:00-07:00", by this device's clock. "" is none.
  quietHours: string;
  // Profiles by name. "" is whichever Slop Voice has selected.
  transcription: string;
  synthesis: string;
  // By synthesis profile, as no two have the same voices.
  voices: Record<string, string>;
  names: string[];
  pronunciations: Record<string, string>;
}

// Only what the user changed: the rest follows Slop Voice's configuration.
export type Overrides = Partial<VoiceSettings>;

export const presets = ["concise", "coach", "pair_programmer", "status_only"] as const;
export const verbosities = ["brief", "normal", "detailed"] as const;
export const tones = ["neutral", "friendly", "formal"] as const;
export const codes = ["cue", "described"] as const;
export const frequencies = ["important", "some", "all"] as const;
export const sensitivities = ["off", "low", "normal", "high"] as const;
export const rates = [0.75, 0.9, 1, 1.1, 1.25, 1.5, 1.75, 2];

// Slop Voice's own limits.
const slowest = 0.5;
const fastest = 2;

const builtIn: VoiceSettings = {
  preset: "concise", verbosity: "normal", tone: "neutral", code: "cue", rate: 1, progress: "some", signals: true, sensitivity: "normal",
  quietHours: "", transcription: "", synthesis: "", voices: {}, names: [], pronunciations: {},
};

const given = (some: Overrides): Overrides => Object.fromEntries(Object.entries(some).filter(([, value]) => value !== undefined));

// settingsOf is what holds for a conversation: the user's changes, over Slop
// Voice's defaults, over the page's.
export function settingsOf(overrides: Overrides, defaults?: Choices["defaults"]): VoiceSettings {
  const { options = {}, ...rest } = defaults ?? {};
  return { ...builtIn, ...given(options), ...given(rest), ...overrides };
}

const quiet = /^([01]\d|2[0-3]):[0-5]\d-([01]\d|2[0-3]):[0-5]\d$/;

export function validQuietHours(text: string) {
  const [from, to] = text.split("-");
  return text === "" || (quiet.test(text) && from !== to);
}

type Check = (value: unknown) => boolean;
const text: Check = value => typeof value === "string";
const oneOf = (all: readonly string[]): Check => value => all.some(one => one === value);
const record = (value: unknown): value is Record<string, string> =>
  typeof value === "object" && value !== null && !Array.isArray(value) && Object.values(value).every(text);

const checks: Record<keyof VoiceSettings, Check> = {
  preset: oneOf(presets), verbosity: oneOf(verbosities), tone: oneOf(tones), code: oneOf(codes),
  progress: oneOf(frequencies), sensitivity: oneOf(sensitivities), signals: value => typeof value === "boolean",
  rate: value => typeof value === "number" && value >= slowest && value <= fastest,
  quietHours: value => typeof value === "string" && validQuietHours(value),
  transcription: text, synthesis: text, voices: record,
  names: value => Array.isArray(value) && value.length <= mostNames && value.every(one => typeof one === "string" && validName(one)),
  pronunciations: value => record(value) && Object.keys(value).length <= mostPronunciations &&
    Object.entries(value).every(([word, sound]) => validWord(word) && validSound(sound)),
};

// overridesIn is what can still be used of something stored, perhaps by
// another version of the page. One bad setting doesn't lose the others.
export function overridesIn(stored: unknown): Overrides {
  if (typeof stored !== "object" || stored === null) return {};
  const all = new Map<string, unknown>(Object.entries(stored));
  return Object.fromEntries(Object.entries(checks).flatMap(([name, check]) => all.has(name) && check(all.get(name)) ? [[name, all.get(name)]] : []));
}
