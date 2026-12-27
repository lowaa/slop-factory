import { useState } from "react";
import { TestRouterProvider } from "@slop-factory/router/testing/provider";
import { MemoryStore } from "@slop-factory/storage";
import type { Connection } from "../model";
import { Shell } from "../shell";
import type { Desk } from "../voice/desk";
import type { CheckParts } from "../voice/setup_check/setup_check";
import type { VoiceAdmin } from "../voice_service/admin";
import { QueryClientProvider } from "@tanstack/react-query";
import { fixtureCache, snapshot } from "./fixtures";

export function Example({ path = "/", initial, dark, voice, voiceCheck, admin }: { path?: string; initial: Connection; dark?: boolean; voice?: Desk; voiceCheck?: CheckParts; admin?: VoiceAdmin }) {
  const [cache] = useState(fixtureCache);
  const [store] = useState(() => {
    const preferences = new MemoryStore();
    if (dark) preferences.set("slop-bot.theme", "dark");
    return preferences;
  });
  const [connection, setConnection] = useState<Connection>(initial);
  const recover = () => setConnection({ state: "connected", snapshot });
  return (
    <TestRouterProvider initialPath={path}>
      <QueryClientProvider client={cache}>
        <Shell voice={voice} voiceCheck={voiceCheck} admin={admin} preferences={store} connection={connection.state === "error" ? { ...connection, retry: recover } : connection} />
      </QueryClientProvider>
    </TestRouterProvider>
  );
}
