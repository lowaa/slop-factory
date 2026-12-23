import { RetentionService } from "../../webapi/gen/slopbot/web/v1/retention_pb";
import { MediaService } from "../../webapi/gen/slopbot/web/v1/media_pb";
import { createContext } from "react";
import { createClient } from "@connectrpc/connect";
import { createConnectTransport } from "@connectrpc/connect-web";
import { QueryClient, queryOptions } from "@tanstack/react-query";
import { ChatService } from "../../webapi/gen/slopbot/web/v1/chat_pb";
import { WebService } from "../../webapi/gen/slopbot/web/v1/web_pb";
import { ManagementService, TicketContextService, SchedulingService, CapacityService, SettingsService, SharingService } from "../../webapi/gen/slopbot/web/v1/management_pb";

export const Connected = createContext(false);
const transport = createConnectTransport({ baseUrl: "/api" });
export const chats = createClient(ChatService, transport);
export const client = createClient(WebService, transport);
const commands = createConnectTransport({ baseUrl: "/api", defaultTimeoutMs: 15000 });
export const media = createClient(MediaService, commands);
export const retention = createClient(RetentionService, commands);
export const management = {
  ...createClient(ManagementService, commands),
  ...createClient(TicketContextService, commands),
  ...createClient(SchedulingService, commands),
  ...createClient(CapacityService, commands),
  ...createClient(SettingsService, commands),
  ...createClient(SharingService, commands),
};

export function createCache() {
  const cache = new QueryClient({ defaultOptions: { queries: {
    retry: false, networkMode: "always", refetchOnWindowFocus: false,
  } } });
  // Drafts include retry IDs. Only discard or a confirmed save should remove them.
  cache.setQueryDefaults(["draft"], { gcTime: Infinity });
  return cache;
}

const request = (signal: AbortSignal) => ({ signal, timeoutMs: 10000 });
export const workKey = ["work"] as const;

export const capabilities = queryOptions({
  queryKey: ["capabilities"],
  queryFn: ({ signal }) => client.getCapabilities({}, request(signal)),
});

export const dashboard = queryOptions({
  queryKey: [...workKey, "dashboard"],
  queryFn: ({ signal }) => client.getDashboard({}, request(signal)),
});

export function ticketDetail(id: string) {
  return queryOptions({
    queryKey: [...workKey, "ticket", id],
    queryFn: ({ signal }) => client.getTicket({ id }, request(signal)),
    gcTime: 30000,
  });
}

export function historyPage(pageToken: string) {
  return queryOptions({
    queryKey: [...workKey, "history", pageToken],
    queryFn: ({ signal }) => client.listTickets({
      pageToken, pageSize: 40, statuses: ["done", "cancelled"],
    }, request(signal)),
    gcTime: 0,
  });
}
