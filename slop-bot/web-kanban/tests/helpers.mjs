// The daemon's calls, answered in the browser tests from mock/api.mjs. Every
// request is recorded, so tests can assert on what the UI sent.

import { FakeApi, Refusal } from "../mock/api.mjs";
import { JSON_TYPE, STREAM_TYPE, requestOf, statusOf, streamEnd, streamMessage } from "../mock/wire.mjs";

export const REPO = "lowaa/slop-factory";

const ISO = "2026-01-01T00:00:00.000Z";

export function ticket(overrides = {}) {
  return {
    id: "1",
    title: "Ticket",
    body: "",
    status: "open",
    agent: {},
    auto_merge: false,
    urgent: false,
    background: false,
    created_by: { kind: "user" },
    repos: [REPO],
    comments: [],
    reviews: [],
    created_at: ISO,
    updated_at: ISO,
    ...overrides,
  };
}

export function comment(id, author, body, created_at = ISO) {
  return { id, author, body, created_at };
}

// A call is named by its RPC, and by the ticket or agent it is about when that
// matters: ("GetTicket", "2").
const about = (rpc, id) => (one) => one.rpc === rpc && (id === undefined || (one.body.id ?? one.body.target) === id);

export function mockApi(tickets, options = {}) {
  const fake = new FakeApi({ ...options, tickets });
  const requests = [];
  let held = [];
  let refusals = [];

  function answerStream(route, { method, request }) {
    const { entries, live } = fake.transcript(request);
    const messages = [{ opened: {} }, ...entries.map((entry) => ({ entry }))].map((item) => streamMessage(fake.encode(method, item)));
    // The answer has to end for the browser to be given it, so a session that
    // may grow answers as one whose stream was lost, for the page to resume.
    const lost = request.follow && live ? { code: "unavailable", message: "the stream was lost" } : undefined;
    return route.fulfill({ contentType: STREAM_TYPE, body: Buffer.concat([...messages, streamEnd(lost)]) });
  }

  async function handle(route, request) {
    const streams = request.headers()["content-type"] === STREAM_TYPE;
    const sent = streams ? requestOf(request.postDataBuffer()) : request.postDataJSON();
    const call = FakeApi.parse(new URL(request.url()).pathname.slice("/api".length), sent);
    if (!call) return route.fulfill({ status: 404, body: "" });
    const one = { rpc: call.method.name, body: call.request, headers: request.headers() };
    requests.push(one);
    const hold = held.find(({ matches }) => matches(one));
    if (hold) {
      hold.arrive();
      await hold.released;
    }
    try {
      const refused = refusals.find(({ matches }) => matches(one));
      if (refused) throw refused.refusal;
      if (streams) return await answerStream(route, call);
      return await route.fulfill({ contentType: JSON_TYPE, body: JSON.stringify(fake.answer(call.method, call.request)) });
    } catch (error) {
      if (!(error instanceof Refusal)) throw error;
      // A stream is always answered, with how it ended last.
      if (streams) return route.fulfill({ contentType: STREAM_TYPE, body: streamEnd(error) });
      return route.fulfill({ status: statusOf(error.code), contentType: JSON_TYPE, body: JSON.stringify(error) });
    }
  }

  return {
    fake,
    get tickets() {
      return fake.tickets;
    },
    count: (rpc, id) => requests.filter(about(rpc, id)).length,
    last: (rpc, id) => requests.findLast(about(rpc, id)),
    // Leaves matching calls unanswered until release(); arrived resolves once
    // one is waiting.
    hold(rpc, id) {
      const { promise: arrived, resolve: arrive } = Promise.withResolvers();
      const { promise: released, resolve } = Promise.withResolvers();
      const one = { matches: about(rpc, id), arrive, released };
      held.push(one);
      return {
        arrived,
        release() {
          held = held.filter((other) => other !== one);
          resolve();
        },
      };
    },
    // Refuses matching calls until the returned function is called.
    refuse(rpc, { code, message, reason, dependents }, id) {
      const one = { matches: about(rpc, id), refusal: new Refusal(code, message, reason, dependents) };
      refusals.push(one);
      return () => {
        refusals = refusals.filter((other) => other !== one);
      };
    },
    setTickets(next) {
      fake.tickets = structuredClone(next);
    },
    setAgents(next) {
      fake.agents = structuredClone(next);
    },
    setWorkflow(on) {
      fake.workflow = on;
    },
    addMessage(message) {
      fake.inbox.push(structuredClone(message));
    },
    addEntries: (agent, entries) => fake.addEntries(agent, entries),
    install: (page) => page.route("**/api/**", handle),
  };
}

// Runs in the page: forces document.visibilityState for polling tests.
export function setVisibilityInPage(visibility) {
  Object.defineProperty(document, "visibilityState", {
    configurable: true,
    get: () => visibility,
  });
  document.dispatchEvent(new Event("visibilitychange"));
}
