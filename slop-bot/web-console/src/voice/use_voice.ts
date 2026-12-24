import { useQuery } from "@tanstack/react-query";
import { useMemo, useSyncExternalStore } from "react";
import { ConnectVoiceTransport, ReadinessWatch, WebAudioPlayer } from "@slop-factory/voice";
import { capabilities, chats } from "../queries";
import { DirectChat } from "./direct_chat";
import { VoiceDesk } from "./voice_desk";

// Where Slop Voice is for the address this page was opened at. Only a daemon
// restart changes it, and a page is reloaded after one that does: its
// security policy names the address too.
function useAddress() {
  return useQuery({ ...capabilities, select: ({ voiceAddress }) => voiceAddress }).data;
}

export function useVoiceDesk(): VoiceDesk | undefined {
  const address = useAddress();
  return useMemo(() => {
    if (!address) return undefined;
    const transport = new ConnectVoiceTransport(address);
    return new VoiceDesk({
      transport, readiness: new ReadinessWatch(transport), chat: new DirectChat(chats), speaker: () => new WebAudioPlayer(),
    });
  }, [address]);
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
