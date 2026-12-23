import { queryOptions } from "@tanstack/react-query";
import { client } from "./queries";

// Which web pages the daemon has enabled and built. The daemon decides; a
// page never guesses at another's presence.
export const pages = queryOptions({
  queryKey: ["pages"],
  queryFn: async ({ signal }) => (await client.listPages({}, { signal, timeoutMs: 10000 })).pages,
});

// The landing page at / lists every page when there are several.
export const landingPath = "/";
