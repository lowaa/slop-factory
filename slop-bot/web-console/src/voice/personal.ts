import type { Choices, Listening, ReadinessWatch, Speech, VoiceTransport } from "@slop-factory/voice";
import { quietAt, untilNextMinute, type Quiet } from "./quiet_hours";
import { readyFor, servicesOf, type Services } from "./services";
import { settingsOf, type Overrides, type VoiceSettings } from "./settings";
import type { SettingsStore } from "./settings_store";

export interface PersonalState {
  // Whose these are.
  chat?: string;
  settings: VoiceSettings;
  // The user has changed some.
  changed: boolean;
  services: Services;
  // What Slop Voice offers. Undefined until it has said.
  choices?: Choices;
  // Quiet hours are on now, and nothing is said unasked.
  quiet?: Quiet;
  // The user would rather go without what they haven't agreed to.
  declined: boolean;
}

export interface PersonalPorts {
  store: SettingsStore;
  transport: Pick<VoiceTransport, "choices">;
  readiness: ReadinessWatch;
  now: () => Date;
  changed: () => void;
}

export const impersonal: PersonalState = {
  settings: settingsOf({}), changed: false, services: { destinations: [], trouble: [] }, declined: false,
};

// Personal is how the open conversation is heard and spoken. Its settings are
// its own, and what the user agreed to holds for all.
export class Personal {
  private readonly ports: PersonalPorts;
  private chat?: string;
  private choices?: Choices;
  private asking?: AbortController;
  // Slop Voice has said what it offers, or couldn't.
  private asked = false;
  private stops: (() => void)[] = [];
  private minute?: ReturnType<typeof setTimeout>;
  // The end of the quiet hours that the user wants speech in after all.
  private speakUntil?: string;
  private readonly declined = new Set<string>();
  state = impersonal;

  constructor(ports: PersonalPorts) {
    this.ports = ports;
  }

  // start is for as long as the page is shown.
  start() {
    if (this.stops.length) return;
    const { store, readiness } = this.ports;
    this.stops = [store.subscribe(() => this.refresh()), readiness.subscribe(() => this.lookAgain())];
    this.lookAgain();
    this.tick();
  }

  stop() {
    for (const stop of this.stops.splice(0)) stop();
    clearTimeout(this.minute);
    this.asking?.abort();
    this.speakUntil = undefined;
  }

  select(chat: string | undefined) {
    this.chat = chat;
    this.refresh();
  }

  change(change: Overrides) {
    if (this.chat) this.ports.store.change(this.chat, change);
    if (!this.stops.length) this.refresh();
  }

  reset() {
    if (this.chat) this.ports.store.reset(this.chat);
  }

  // agree lets what this conversation uses go where it goes.
  agree() {
    this.ports.store.agree(this.state.services.destinations.map(({ consent }) => consent));
  }

  withdraw(consent: string) {
    this.declined.delete(consent);
    this.ports.store.withdraw(consent);
  }

  decline() {
    for (const { consent, agreed } of this.state.services.destinations) if (!agreed) this.declined.add(consent);
    this.refresh();
  }

  speakAnyway() {
    this.speakUntil = this.state.quiet?.until;
    this.refresh();
  }

  // lookAgain asks Slop Voice what it offers now.
  lookAgain() {
    this.asking?.abort();
    const asking = new AbortController();
    this.asking = asking;
    this.ports.transport.choices(asking.signal).then(choices => {
      if (asking.signal.aborted) return;
      this.choices = choices;
      this.settled();
    }, () => {
      // What it last said may still hold, and readiness tells the rest.
      if (!asking.signal.aborted) this.settled();
    });
  }

  private settled() {
    this.asked = true;
    this.refresh();
  }

  // ready is undefined until it is known how the conversation begins, and
  // whether there is something to ask the user first.
  ready() {
    if (!this.asked) return undefined;
    return readyFor(this.ports.readiness.snapshot(), this.state.settings, this.state.services);
  }

  listening(): Listening {
    const { settings: { transcription, names } } = this.state;
    return { profile: transcription, names, consents: this.ports.store.consents() };
  }

  speech(): { voice: string; how: Omit<Speech, "source" | "text"> } {
    const { settings, services: { synthesis } } = this.state;
    const { preset, verbosity, tone, code, names, rate, pronunciations } = settings;
    const voice = settings.voices[synthesis?.name ?? settings.synthesis] ?? "";
    return {
      // One that the service has no more would be refused.
      voice: synthesis && !synthesis.voices.includes(voice) ? "" : voice,
      how: { options: { preset, verbosity, tone, code, names }, profile: settings.synthesis, rate, pronunciations, consents: this.ports.store.consents() },
    };
  }

  private refresh() {
    const { store, now } = this.ports;
    const overrides = this.chat ? store.of(this.chat) : {};
    const settings = settingsOf(overrides, this.choices?.defaults);
    const services = servicesOf(settings, this.choices, store.consents());
    const quiet = quietAt(settings.quietHours, now());
    if (quiet?.until !== this.speakUntil) this.speakUntil = undefined;
    const open = services.destinations.filter(({ agreed }) => !agreed);
    this.state = {
      chat: this.chat, settings, services, choices: this.choices, changed: Object.keys(overrides).length > 0,
      quiet: this.speakUntil ? undefined : quiet,
      declined: open.length > 0 && open.every(({ consent }) => this.declined.has(consent)),
    };
    this.ports.changed();
  }

  private readonly tick = () => {
    this.refresh();
    this.minute = setTimeout(this.tick, untilNextMinute(this.ports.now()));
  };
}
