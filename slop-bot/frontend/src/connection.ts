import { useEffect, useState } from "react";
import { createClient } from "@connectrpc/connect";
import { createConnectTransport } from "@connectrpc/connect-web";
import { WebService } from "../../webapi/gen/slopbot/web/v1/web_pb";
import type { Connection } from "./model";

export const client = createClient(WebService, createConnectTransport({ baseUrl: "/api" }));

export function useConnection(): Connection {
  const [attempt, setAttempt] = useState(0);
  const [connection, setConnection] = useState<Connection>({
    state: "disconnected", exposed: document.documentElement.dataset.exposed === "true",
  });
  useEffect(() => {
    const controller = new AbortController();
    const { signal } = controller;
    const retry = () => setAttempt(attempt + 1);
    void client.getCapabilities({}, { signal, timeoutMs: 10000 }).then(({ healthy, exposed }) => {
      if (!signal.aborted) setConnection(healthy ? { state: "connected", exposed } : { state: "error", exposed, retry });
    }, () => {
      // An outage is no evidence the listener is local again.
      if (!signal.aborted) setConnection(previous => ({ state: "error", exposed: previous.exposed, retry }));
    });
    return () => controller.abort();
  }, [attempt]);
  return connection;
}
