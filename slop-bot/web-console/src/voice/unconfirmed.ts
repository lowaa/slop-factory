import { jsonCodec, readValue, writeValue, type KeyValueStore } from "@slop-factory/storage";

// A prompt on its way: which it is, and where its chat had got to before it.
export interface Sending {
  chat: string;
  requestId: string;
  cursor: string;
}

const isSending = (value: unknown): value is Sending =>
  typeof value === "object" && value !== null &&
  "chat" in value && typeof value.chat === "string" &&
  "requestId" in value && typeof value.requestId === "string" &&
  "cursor" in value && typeof value.cursor === "string";

const stored = {
  key: "slop-bot-voice-sending",
  codec: jsonCodec((value): value is Sending[] => Array.isArray(value) && value.every(isSending)),
  fallback: [],
};

// Unconfirmed remembers the prompts that nobody has said arrived, for a page
// that the phone reloads meanwhile. Never what they say: Console keeps
// private content out of the browser's storage.
export class Unconfirmed {
  private readonly store: KeyValueStore;
  // From before this page was loaded.
  private before: Sending[];

  constructor(store: KeyValueStore) {
    this.store = store;
    this.before = this.all();
  }

  private all(): Sending[] {
    return readValue(this.store, stored);
  }

  left(chat: string) {
    return this.before.filter(sending => sending.chat === chat);
  }

  add(sending: Sending) {
    writeValue(this.store, stored, [...this.all().filter(({ requestId }) => requestId !== sending.requestId), sending]);
  }

  remove(requestId: string) {
    const rest = this.all().filter(sending => sending.requestId !== requestId);
    this.before = this.before.filter(sending => sending.requestId !== requestId);
    if (rest.length) writeValue(this.store, stored, rest);
    else this.store.remove(stored.key);
  }
}
