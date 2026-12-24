import { Code, ConnectError, createClient, type Client, type Interceptor, type Transport } from "@connectrpc/connect";
import { createConnectTransport } from "@connectrpc/connect-web";
import { AdminService } from "@slop-factory/voice/admin";
import { Store } from "../voice/store";

const keyHeader = "X-Slop-Voice-Admin-Secret";
const timeoutMs = 15000;

// Where the page stands with a Slop Voice's administration. What each refusal
// means is in slop-voice/docs/administration.md.
export type Standing =
  | "asking"
  | "off"
  // It answers for voice, and is from before administration.
  | "old"
  | "insecure"
  | "unreachable"
  | "locked"
  // The key that was given is wrong, or no longer right.
  | "refused"
  | "open";

export interface VoiceAdminOptions {
  address: string;
  // Whether voice answers there, which tells an old Slop Voice from none.
  voiceAnswers: () => Promise<boolean>;
  secure?: boolean;
  connect?: (guard: Interceptor) => Transport;
  // How often to ask about a running job, and about everything else.
  pace?: { job: number; rest: number };
}

// away reports whether no answer came, so that nobody knows what was done.
export function away(error: unknown) {
  return [Code.Unavailable, Code.Unknown, Code.Canceled, Code.DeadlineExceeded].includes(ConnectError.from(error).code);
}

function privateAddress(address: string) {
  const { protocol, hostname } = new URL(address);
  return protocol === "https:" || hostname === "localhost" || hostname === "[::1]" || /^127(\.\d+){3}$/.test(hostname);
}

// VoiceAdmin holds the admin key, which is nowhere else: not in storage, the
// address, a query's key or an error.
export class VoiceAdmin {
  readonly standing = new Store<Standing>("asking");
  readonly client: Client<typeof AdminService>;
  readonly pace: { job: number; rest: number };
  readonly #mayAsk: boolean;
  readonly #voiceAnswers: () => Promise<boolean>;
  #key = "";

  constructor({ address, voiceAnswers, secure = window.isSecureContext, pace = { job: 1000, rest: 10000 }, connect }: VoiceAdminOptions) {
    this.#mayAsk = secure && privateAddress(address);
    this.#voiceAnswers = voiceAnswers;
    this.pace = pace;
    connect ??= guard => createConnectTransport({ baseUrl: address, useBinaryFormat: true, defaultTimeoutMs: timeoutMs, interceptors: [guard] });
    this.client = createClient(AdminService, connect(this.#guard));
  }

  // look finds out whether there is administration to be had, which a call
  // without the key is always told.
  async look() {
    if (!this.#mayAsk) {
      this.standing.set("insecure");
      return;
    }
    if (this.#key) return;
    try {
      await this.client.getHealth({});
    } catch (error) {
      if (!away(error)) return;
      const old = await this.#voiceAnswers();
      if (!this.#key) this.standing.set(old ? "old" : "unreachable");
    }
  }

  // unlock resolves to whether an answer came. standing has what it was.
  async unlock(key: string) {
    if (!this.#mayAsk) return true;
    // Nothing else fits in a header, so it can't be the key.
    if (!/^[\x21-\x7e]+$/.test(key)) {
      this.standing.set("refused");
      return true;
    }
    this.#key = key;
    try {
      await this.client.getHealth({});
    } catch (error) {
      if (this.#key !== key) return true;
      if (away(error)) {
        this.#key = "";
        return false;
      }
      // Any other fault comes from behind the check of the key.
    }
    if (this.#key === key) this.standing.set("open");
    return true;
  }

  lock() {
    this.#drop("locked");
  }

  #drop(standing: Standing) {
    this.#key = "";
    this.standing.set(standing);
  }

  readonly #guard: Interceptor = next => async request => {
    const key = this.#key;
    if (key) request.header.set(keyHeader, key);
    try {
      return await next(request);
    } catch (error) {
      // An answer about a key that has since been replaced says nothing.
      if (key === this.#key) this.#refused(ConnectError.from(error).code, request.method.name, key);
      throw error;
    }
  };

  #refused(code: Code, method: string, key: string) {
    if (code === Code.Unauthenticated) this.#drop(key ? "refused" : "locked");
    if (code === Code.PermissionDenied) this.#drop("insecure");
    // Of another method it only says that this Slop Voice hasn't got it.
    if (code === Code.Unimplemented && method === AdminService.method.getHealth.name) this.#drop("off");
  }
}
