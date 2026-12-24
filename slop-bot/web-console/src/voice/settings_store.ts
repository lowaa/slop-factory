import { jsonCodec, readValue, writeValue, type Codec, type KeyValueStore, type StoredValue } from "@slop-factory/storage";
import { overridesIn, type Overrides } from "./settings";

// Old conversations make room for new ones, so that storage can't fill up.
const mostChats = 200;

type Chats = [id: string, overrides: Overrides][];

const chatsCodec: Codec<Chats> = {
  encode: chats => JSON.stringify(chats),
  decode: text => {
    const all = jsonCodec((parsed): parsed is unknown[] => Array.isArray(parsed)).decode(text);
    return all?.flatMap((one): Chats => Array.isArray(one) && typeof one[0] === "string" ? [[one[0], overridesIn(one[1])]] : []);
  },
};

const chats: StoredValue<Chats> = { key: "slop-bot.voice.conversations", codec: chatsCodec, fallback: [] };
const consents: StoredValue<string[]> = {
  key: "slop-bot.voice.consents", fallback: [],
  codec: jsonCodec((parsed): parsed is string[] => Array.isArray(parsed) && parsed.every(one => typeof one === "string")),
};

// SettingsStore keeps in this browser what the user chose for each
// conversation, and which other machines they let their voice go to.
export class SettingsStore {
  private readonly store: KeyValueStore;

  constructor(store: KeyValueStore) {
    this.store = store;
  }

  of(chat: string): Overrides {
    return readValue(this.store, chats).find(([id]) => id === chat)?.[1] ?? {};
  }

  change(chat: string, change: Overrides) {
    this.replace(chat, { ...this.of(chat), ...change });
  }

  reset(chat: string) {
    this.replace(chat, {});
  }

  private replace(chat: string, overrides: Overrides) {
    const others = readValue(this.store, chats).filter(([id]) => id !== chat);
    const all: Chats = Object.keys(overrides).length ? [...others, [chat, overrides]] : others;
    writeValue(this.store, chats, all.slice(-mostChats));
  }

  consents() {
    return readValue(this.store, consents);
  }

  agree(to: string[]) {
    writeValue(this.store, consents, [...new Set([...this.consents(), ...to])]);
  }

  withdraw(from: string) {
    writeValue(this.store, consents, this.consents().filter(one => one !== from));
  }

  // subscribe is told of changes in other tabs too.
  subscribe(listener: () => void) {
    const stops = [chats.key, consents.key].map(key => this.store.subscribe(key, listener));
    return () => { for (const stop of stops) stop(); };
  }
}
