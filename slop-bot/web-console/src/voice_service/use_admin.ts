import { useQuery } from "@tanstack/react-query";
import { useMemo } from "react";
import { ConnectVoiceTransport } from "@slop-factory/voice";
import { capabilities } from "../queries";
import { VoiceAdmin } from "./admin";

// The one that has the key, for as long as the page is loaded.
export function useVoiceAdmin(): VoiceAdmin | undefined {
  const { data: address } = useQuery({ ...capabilities, select: ({ voiceAddress }) => voiceAddress });
  return useMemo(() => {
    if (!address) return undefined;
    const voice = new ConnectVoiceTransport(address);
    return new VoiceAdmin({ address, voiceAnswers: async () => (await voice.readiness()).status !== "unreachable" });
  }, [address]);
}
