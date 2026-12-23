import { once } from "node:events";
import { test, expect } from "../../../dev-tools/browser/fixture.mjs";
import { createMockServer } from "../mock/server.mjs";
import { mockApi, setVisibilityInPage, ticket } from "./helpers.mjs";

const STAMP = "2026-01-01T00:00:00.000Z";
const AGENT = "t1-ac25e425bc3dad4a";
const entry = (pos) => ({ pos, kind: "assistant", text: `entry ${pos}`, at: STAMP });
const upTo = (last) => Array.from({ length: last }, (_, i) => entry(i + 1));

const live = (count) =>
  mockApi([ticket({ id: "1", harnesses: [{ agent: AGENT, role: "dev", state: "working", started: STAMP }] })], {
    transcripts: { [AGENT]: upTo(count) },
  });

async function openSession(page, api) {
  await api.install(page);
  await page.goto("/");
  await page.getByTestId("ticket-card").click();
  await page.getByTestId("tab-session").click();
}

test.describe("a live session", () => {
  // A real server, for the one thing an intercepted request can't do: answer a
  // bit at a time.
  let server;
  let follows;
  let api;
  test.beforeEach(async ({ page }) => {
    api = live(2);
    follows = [];
    server = createMockServer(api.fake);
    server.on("request", (_, res) => follows.push(res));
    server.listen(0, "127.0.0.1");
    await once(server, "listening");
    await openSession(page, api);
    await expect(page.getByTestId("transcript-entry")).toHaveCount(2);
    await page.route("**/*ObserveService/StreamTranscript", (route) =>
      route.continue({ url: `http://127.0.0.1:${server.address().port}${new URL(route.request().url()).pathname}` }),
    );
    await expect.poll(() => follows.length).toBe(1);
  });
  test.afterEach(() => {
    server.closeAllConnections();
    server.close();
  });

  test("shows what it says as it says it, over one stream", async ({ page }) => {
    for (const pos of [3, 4]) {
      api.addEntries(AGENT, [entry(pos)]);
      await expect(page.getByTestId("transcript-entry")).toHaveCount(pos);
    }
    expect(follows).toHaveLength(1);

    const closed = once(follows[0], "close");
    await page.getByTestId("tab-comments").click();
    await closed;
  });

  test("carries on where it was after the stream is lost", async ({ page }) => {
    api.addEntries(AGENT, [entry(3)]);
    await expect(page.getByTestId("transcript-entry")).toHaveCount(3);
    const resumed = page.waitForRequest((r) => r.url().endsWith("/StreamTranscript") && r.postData().includes(`"after":"3"`));
    follows[0].destroy();
    await resumed;
    api.addEntries(AGENT, [entry(4)]);
    await expect(page.getByTestId("transcript-entry")).toContainText(["entry 1", "entry 2", "entry 3", "entry 4"]);
    expect(follows).toHaveLength(2);
  });

  test("isn't followed while the page is out of view", async ({ page }) => {
    const closed = once(follows[0], "close");
    await page.evaluate(setVisibilityInPage, "hidden");
    await closed;
    api.addEntries(AGENT, [entry(3)]);
    await page.evaluate(setVisibilityInPage, "visible");
    await expect(page.getByTestId("transcript-entry")).toHaveCount(3);
    expect(follows).toHaveLength(2);
  });
});

test("a stream that has gone quiet is opened again", async ({ page }) => {
  const api = live(1);
  await page.clock.install();
  await api.install(page);
  await page.goto("/");
  await page.getByTestId("ticket-card").click();
  await page.getByTestId("tab-session").click();
  await expect(page.getByTestId("transcript-entry")).toHaveCount(1);
  const quiet = api.hold("StreamTranscript");
  await page.clock.runFor(2500);
  await quiet.arrived;
  const asked = api.count("StreamTranscript");
  await page.clock.runFor(40_000);
  expect(api.count("StreamTranscript")).toBe(asked);
  await page.clock.runFor(5500);
  await page.clock.runFor(2500);
  await expect.poll(() => api.count("StreamTranscript")).toBe(asked + 1);
  quiet.release();
});

test("earlier messages are read a page at a time", async ({ page }) => {
  const api = live(250);
  await openSession(page, api);
  const entries = page.getByTestId("transcript-entry");
  await expect(entries).toHaveCount(120);
  const earlier = page.getByTestId("transcript-load-earlier");
  for (const [before, shown] of [["131", 240], ["11", 250]]) {
    const asked = page.waitForRequest((r) => r.url().endsWith("/StreamTranscript") && r.postData().includes(`"before":"${before}"`));
    await earlier.click();
    await asked;
    await expect(entries).toHaveCount(shown);
  }
  await expect(entries.first()).toContainText("entry 1");
  await expect(earlier).toHaveCount(0);
});

test("a session that can't be read says so, and can be tried again", async ({ page }) => {
  const api = live(1);
  const recover = api.refuse("StreamTranscript", { code: "internal", message: "the disk is full" });
  await openSession(page, api);
  await expect(page.getByTestId("transcript-error")).toContainText("the disk is full");
  recover();
  await page.getByTestId("transcript-error").getByRole("button", { name: "Retry" }).click();
  await expect(page.getByTestId("transcript-entry")).toHaveCount(1);
});
