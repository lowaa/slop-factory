import { useQuery, useQueryClient, type QueryClient } from "@tanstack/react-query";
import { Code, ConnectError } from "@connectrpc/connect";
import { useMemo, useSyncExternalStore } from "react";
import { browserSessionStore, type KeyValueStore } from "@slop-factory/storage";
import { ConnectVoiceTransport, ReadinessWatch, WebAudioPlayer } from "@slop-factory/voice";
import { chatOptions } from "../chat_api";
import { capabilities, chats, ticketDetail } from "../queries";
import type { Desk } from "./desk";
import { DirectChat } from "./direct_chat";
import { SettingsStore } from "./settings_store";
import { VoiceDesk } from "./voice_desk";
import type { TicketTitle } from "./wording";

// Where Slop Voice is for the address this page was opened at. Only a daemon
// restart changes it, and a page is reloaded after one that does: its
// security policy names the address too.
function useAddress() {
  return useQuery({ ...capabilities, select: ({ voiceAddress }) => voiceAddress }).data;
}

async function ticketTitle(cache: QueryClient, id: string): Promise<TicketTitle> {
  try {
    const { ticket } = await cache.fetchQuery(ticketDetail(id));
    return ticket && { title: ticket.title };
  } catch (error) {
    return ConnectError.from(error).code === Code.NotFound ? "missing" : undefined;
  }
}

export function useVoiceDesk(store: KeyValueStore): Desk | undefined {
  const address = useAddress();
  const cache = useQueryClient();
  return useMemo(() => {
    if (!address) return undefined;
    const transport = new ConnectVoiceTransport(address);
    return new VoiceDesk({
      transport, readiness: new ReadinessWatch(transport), chat: new DirectChat(chats), speaker: () => new WebAudioPlayer(),
      ticket: id => ticketTitle(cache, id), repositories: async () => (await cache.fetchQuery(chatOptions)).repositories,
      settings: new SettingsStore(store), storage: browserSessionStore(),
    });
  }, [address, cache, store]);
}

// For a page that only links to Voice.
export function useVoiceWatch(): ReadinessWatch | undefined {
  const address = useAddress();
  return useMemo(() => address ? new ReadinessWatch(new ConnectVoiceTransport(address)) : undefined, [address]);
}

const never = () => () => {};

export function useReadiness(watch: ReadinessWatch | undefined) {
  return useSyncExternalStore(watch?.subscribe ?? never, () => watch?.snapshot());
}

export function useVoiceReady(watch: ReadinessWatch | undefined) {
  return useReadiness(watch)?.status === "ready";
}
