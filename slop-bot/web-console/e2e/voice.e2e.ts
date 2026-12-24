import assert from "node:assert/strict";
import { randomUUID } from "node:crypto";
import { join, resolve } from "node:path";
import { DatabaseSync } from "node:sqlite";
import { chromium } from "playwright";
import { build } from "vite";
import { scenario, stepTimeout } from "./fixture.ts";
import { gateway, origin } from "./gateway.ts";
import { voiceContract, type World } from "./voice_contract.ts";

const root = resolve(import.meta.dirname, "..");

// No Console page has the adapter yet, so the test adds it to one.
async function bundle(entry: string) {
  const [result] = [await build({
    root, configFile: false, logLevel: "error", resolve: { dedupe: ["@bufbuild/protobuf"] },
    build: { write: false, lib: { entry: join(root, "e2e", entry), formats: ["iife"], name: "rig" } },
    define: { "process.env.NODE_ENV": '"production"' },
  })].flat();
  assert.ok("output" in result);
  return result.output[0].code;
}

function service(backend: () => string) {
  return async (method: string, body: object) => {
    const response = await fetch(`${backend()}/api/slopbot.web.v1.ChatService/${method}`, {
      method: "POST", body: JSON.stringify(body),
      headers: { "Connect-Protocol-Version": "1", "Content-Type": "application/json", Origin: backend() },
    });
    assert.equal(response.status, 200, method);
    return response.json();
  };
}

await scenario("the direct voice chat adapter through the HTTPS gateway", async (t, box) => {
  let daemon = await box.start(false, "0", origin);
  t.after(() => daemon.stop());
  const { port } = new URL(daemon.origin);
  const proxy = await gateway(box.home, daemon.origin);
  t.after(() => proxy.close());
  Object.assign(proxy.state, { admitted: true, oldWorker: false });
  const browser = await chromium.launch({ args: proxy.args });
  t.after(() => browser.close());
  const context = await browser.newContext({ viewport: { width: 360, height: 720 }, isMobile: true, hasTouch: true });
  context.setDefaultTimeout(stepTimeout);
  await context.addCookies([proxy.cookie]);
  await context.addInitScript({ content: await bundle("voice_direct.ts") });
  const page = await context.newPage();
  const errors: Error[] = [];
  page.on("pageerror", error => errors.push(error));
  await page.goto(origin + "/manage/?view=settings");

  const call = service(() => daemon.origin);
  const world: World = {
    page,
    async stored(id) {
      const { chat, messages = [] } = await call("GetChat", { id, pageSize: 100 });
      return { live: chat.live ?? false, turn: chat.turnId, messages };
    },
    async create(title, model) {
      const { chat } = await call("CreateChat", { requestId: randomUUID(), title, scope: { kind: "global" }, settings: { model } });
      return chat.id;
    },
    async setModel(id, model) {
      const { chat } = await call("GetChat", { id });
      await call("UpdateChat", { id, settings: { ...chat.settings, model } });
    },
    loseReceipt(of) { proxy.chat.loseReceipt = of; },
    sever: text => proxy.chat.sever(text),
    restore() { proxy.chat.down = false; },
    expire(message) {
      const db = new DatabaseSync(join(box.env.XDG_DATA_HOME, "slop-bot", "conversations.db"));
      try {
        assert.equal(db.prepare("DELETE FROM messages WHERE id = ?").run(message).changes, 1);
      } finally {
        db.close();
      }
    },
    async restartDaemon() {
      await daemon.stop();
      daemon = await box.start(false, port, origin);
    },
  };
  await voiceContract(t, world);
  assert.deepEqual(errors, []);
});
