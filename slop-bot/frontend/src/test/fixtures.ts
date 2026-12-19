import { create, fromJsonString } from "@bufbuild/protobuf";
import { Code, ConnectError } from "@connectrpc/connect";
import { GetDashboardResponseSchema, GetTicketResponseSchema, ListTicketsResponseSchema, TicketSchema } from "../../../webapi/gen/slopbot/web/v1/web_pb";
import dashboard from "../../../webapi/fixtures/dashboard.json?raw";
import detail from "../../../webapi/fixtures/ticket.json?raw";
import { createCache, historyPage, ticketDetail } from "../queries";

export const tickets = Array.from({ length: 60 }, (_, i) => create(TicketSchema, {
  id: String(i + 1), title: `Review sample component ${i + 1}`, status: "open", repos: ["sample"],
}));

export const snapshot = create(GetDashboardResponseSchema, { queue: tickets });
export const busy = fromJsonString(GetDashboardResponseSchema, dashboard);
busy.limits[0].held = true;
busy.limits[0].backgroundHeld = true;
busy.agents.push(createFromWaiting());

function createFromWaiting() {
  return { ...busy.agents[0], id: "worker-8", ticket: "8", state: "waiting_user", note: "Checking scope" };
}

export function fixtureCache() {
  const cache = createCache();
  cache.setQueryDefaults(["work"], { enabled: false });
  for (const ticket of tickets) {
    cache.setQueryData(ticketDetail(ticket.id).queryKey, create(GetTicketResponseSchema, {
      ticket, body: "Check the keyboard order and contrast of the navigation links.",
    }));
  }
  cache.setQueryData(ticketDetail("7").queryKey, fromJsonString(GetTicketResponseSchema, detail));
  cache.setQueryData(historyPage("").queryKey, create(ListTicketsResponseSchema, {}));
  cache.getQueryCache().build(cache, { queryKey: ticketDetail("999").queryKey }).setState({
    status: "error", error: new ConnectError("missing", Code.NotFound),
  });
  return cache;
}
