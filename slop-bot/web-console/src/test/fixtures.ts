import { options, running } from "./chat";
import { create, fromJsonString } from "@bufbuild/protobuf";
import { Code, ConnectError } from "@connectrpc/connect";
import { GetDashboardResponseSchema, GetTicketResponseSchema, ListTicketsResponseSchema, TicketSchema, WebPageSchema } from "../../../webapi/gen/slopbot/web/v1/web_pb";
import dashboard from "../../../webapi/fixtures/dashboard.json?raw";
import detail from "../../../webapi/fixtures/ticket.json?raw";
import { pages } from "../pages";
import { createCache, historyPage, ticketDetail } from "../queries";

export const tickets = Array.from({ length: 60 }, (_, i) => create(TicketSchema, {
  id: String(i + 1), title: `Review sample component ${i + 1}`, status: "open", repos: ["sample"],
}));

tickets[0].needs = ["gpu"];
tickets[0].unmetNeeds = "needs gpu; this host provides host:den";

tickets[2].status = "in_progress";
tickets[2].workedOn = "den";

export const snapshot = create(GetDashboardResponseSchema, { queue: tickets });
export const busy = fromJsonString(GetDashboardResponseSchema, dashboard);
busy.limits[0].held = true;
busy.limits[0].backgroundHeld = true;
busy.agents.push({ ...busy.agents[0], id: "worker-8", ticket: "8", state: "waiting_user", note: "Checking scope" });

export const draining = fromJsonString(GetDashboardResponseSchema, JSON.stringify({
  ...JSON.parse(dashboard),
  host: {
    state: "draining", since: "2026-01-01T12:00:00Z", agents: "2",
    left: [{ agent: "worker-7", ticket: "7", doing: "in_turn" }],
  },
}));
draining.agents[0].drain = "in_turn";
draining.agents.push({ ...draining.agents[0], id: "worker-8", ticket: "8", state: "waiting_user", drain: "paused", parkedAt: "2026-01-01T12:01:00Z" });

export const ticketsAway = fromJsonString(GetDashboardResponseSchema, JSON.stringify({
  ...JSON.parse(dashboard), queue: [],
  ticketsAway: { error: "the ticketing system can't be reached: connection refused", since: "2026-01-01T12:00:00Z" },
}));

export const webPages = [
  create(WebPageSchema, { id: "console", name: "Console", summary: "Run your agents and answer their questions", path: "/manage/" }),
  create(WebPageSchema, { id: "kanban", name: "Kanban", summary: "See every ticket and where it's up to", path: "/kanban/" }),
];

export function fixtureCache() {
  const cache = createCache();
  cache.setQueryDefaults(pages.queryKey, { enabled: false });
  cache.setQueryData(pages.queryKey, webPages);
  cache.setQueryDefaults(["work"], { enabled: false });
  cache.setQueryDefaults(["media"], { enabled: false });
  cache.setQueryDefaults(["preview"], { enabled: false });
  cache.setQueryDefaults(["chat-options"], { enabled: false });
  cache.setQueryDefaults(["chat-history"], { enabled: false });
  cache.setQueryDefaults(["chat-home"], { enabled: false });
  cache.setQueryData(["chat-options"], options);
  cache.setQueryData(["chat-history", "", false, false, undefined], { pages: [{ chats: [running] }], pageParams: [""] });
  cache.setQueryData(["chat-history", "", false, false, "7"], { pages: [{ chats: [running] }], pageParams: [""] });
  for (const ticket of tickets) {
    cache.setQueryData(ticketDetail(ticket.id).queryKey, create(GetTicketResponseSchema, {
      ticket, body: "Check the keyboard order and contrast of the navigation links.",
    }));
  }
  cache.setQueryData(ticketDetail("4").queryKey, create(GetTicketResponseSchema, {
    ticket: tickets[3], transitions: ["cancelled"],
    blocks: [{ id: "5", title: "Waits", status: "open" }, { id: "6", title: "Finished", status: "done" }],
  }));
  cache.setQueryData(ticketDetail("12").queryKey, create(GetTicketResponseSchema, {
    ticket: create(TicketSchema, { id: "12", version: "3", title: "Move the parser", status: "cancelled" }),
  }));
  cache.setQueryData(ticketDetail("7").queryKey, fromJsonString(GetTicketResponseSchema, detail));
  cache.setQueryData(historyPage("").queryKey, create(ListTicketsResponseSchema, {}));
  cache.getQueryCache().build(cache, { queryKey: ticketDetail("999").queryKey }).setState({
    status: "error", error: new ConnectError("missing", Code.NotFound),
  });
  return cache;
}
