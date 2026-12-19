import { createClient } from "@connectrpc/connect";
import { createConnectTransport } from "@connectrpc/connect-web";
import { WebService } from "../../webapi/gen/slopbot/web/v1/web_pb";

const client = createClient(WebService, createConnectTransport({ baseUrl: "/api", defaultTimeoutMs: 15000 }));

export async function follow(after?: bigint) {
  const cursor = after ?? (await client.getDashboard({})).cursor;
  const stream = client.followActivity({ after: cursor })[Symbol.asyncIterator]();
  const checkpoint = await stream.next();
  if (checkpoint.done || checkpoint.value.cursor !== cursor) throw new Error("Missing checkpoint");
  async function* events() {
    for await (const batch of { [Symbol.asyncIterator]: () => stream }) {
      for (const event of batch.events) yield { kind: event.kind, seq: event.seq };
    }
  }
  const pending = events();
  return {
    nextEvent: async () => {
      const event = await pending.next();
      if (event.done) throw new Error("Stream ended");
      return event.value;
    },
    close: () => pending.return(),
  };
}
