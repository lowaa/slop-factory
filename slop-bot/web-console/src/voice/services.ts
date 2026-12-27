import type { Choice, Choices, Readiness } from "@slop-factory/voice";
import type { VoiceSettings } from "./settings";

export type Chosen = "transcription" | "synthesis";

// Somewhere that a conversation's words go, off the machine Slop Voice is on.
export interface Destination {
  kind: Chosen | "summary";
  service: string;
  host: string;
  // Slop Voice's own machine takes the data and passes it on.
  relayed: boolean;
  consent: string;
  agreed: boolean;
}

export interface Services {
  transcription?: Choice;
  synthesis?: Choice;
  summary?: Choice;
  destinations: Destination[];
  // What the user chose and can't be used. Nothing else stands in for it.
  // gone: Slop Voice offers it no more.
  trouble: { kind: Chosen; name: string; why: "gone" | "failed" | "loading" }[];
}

const using = ["transcription", "synthesis", "summary"] as const;

// servicesOf is what a conversation with these settings uses.
export function servicesOf(settings: VoiceSettings, choices: Choices | undefined, consents: string[]): Services {
  const services: Services = { destinations: [], trouble: [] };
  if (!choices) return services;
  for (const kind of using) {
    const name = kind === "summary" ? "" : settings[kind];
    const choice = choices.choices.find(c => c.kind === kind && (name ? c.name === name : c.selected));
    if (name && kind !== "summary" && choice?.state !== "ready") {
      services.trouble.push({ kind, name, why: choice ? (choice.state === "loading" ? "loading" : "failed") : "gone" });
    }
    if (!choice) continue;
    services[kind] = choice;
    const { destination } = choice;
    if (destination) services.destinations.push({ kind, service: choice.name, ...destination, agreed: consents.includes(destination.consent) });
  }
  return services;
}

// deaf is why nothing can be taken down in a conversation, until the user has
// chosen: its service can't be used, or they haven't let their voice go there.
export function deaf({ destinations, trouble }: Services) {
  if (trouble.some(({ kind }) => kind === "transcription")) return "trouble";
  return destinations.some(({ kind, agreed }) => kind === "transcription" && !agreed) ? "consent" : undefined;
}

// isSilent reports whether nothing can be read aloud in a conversation, for the
// same reasons.
export function isSilent({ destinations, trouble }: Services) {
  return trouble.some(({ kind }) => kind === "synthesis") || destinations.some(({ kind, agreed }) => kind === "synthesis" && !agreed);
}

// readyFor is readiness for a conversation: one that doesn't use a service
// that is down isn't kept waiting for it.
export function readyFor(readiness: Readiness | undefined, settings: VoiceSettings, services: Services): Readiness | undefined {
  if (readiness?.status !== "not_ready" || !readiness.components.length) return readiness;
  const waiting = readiness.components.filter(({ kind, state }) => {
    if (state === "ready") return false;
    const chosen = kind === "transcription" || kind === "synthesis";
    return chosen ? !settings[kind] || services[kind]?.state !== "ready" : state !== "unconfigured";
  });
  if (waiting.length) return { status: "not_ready", components: waiting };
  const works = (wanted: string) => readiness.components.some(({ kind, state }) => kind === wanted && state === "ready");
  return { status: "ready", handsFree: works("speech_detection") && works("turn_detection") };
}
