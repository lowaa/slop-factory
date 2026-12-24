import type { VoiceSettings } from "./settings";

// What the choices are called on screen.
type Names<K extends keyof VoiceSettings> = Record<VoiceSettings[K] & string, string>;

export const presetNames: Names<"preset"> = {
  concise: "Concise", coach: "Coach", pair_programmer: "Pair programmer", status_only: "Status only",
};
export const presetHints: Names<"preset"> = {
  concise: "The answer and little else.", coach: "What it means and what to do next.",
  pair_programmer: "The reasoning too.", status_only: "Only whether it is done, failed or waiting for you.",
};
export const verbosityNames: Names<"verbosity"> = { brief: "Brief", normal: "Normal", detailed: "Detailed" };
export const toneNames: Names<"tone"> = { neutral: "Neutral", friendly: "Friendly", formal: "Formal" };
export const codeNames: Names<"code"> = { cue: "Just say it’s on screen", described: "Describe it in a few words" };
export const frequencyNames: Names<"progress"> = { all: "Every milestone", some: "A milestone a minute at most", important: "Only what needs you" };
export const sensitivityNames: Names<"sensitivity"> = {
  off: "Off: use Stop speaking", low: "Low: for noisy places", normal: "Normal", high: "High: for a quiet voice",
};
