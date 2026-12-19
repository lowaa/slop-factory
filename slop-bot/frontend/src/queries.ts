import { createClient } from "@connectrpc/connect";
import { createConnectTransport } from "@connectrpc/connect-web";
import { QueryClient, queryOptions } from "@tanstack/react-query";
import { WebService } from "../../webapi/gen/slopbot/web/v1/web_pb";

export const client = createClient(WebService, createConnectTransport({ baseUrl: "/api" }));

export function createCache() {
  return new QueryClient({ defaultOptions: { queries: {
    retry: false, networkMode: "always", refetchOnWindowFocus: false,
  } } });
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
