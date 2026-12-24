import assert from "node:assert/strict";
import { mkdirSync, mkdtempSync, readFileSync, symlinkSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join, resolve } from "node:path";
import { it, type TestContext } from "node:test";
import { setTimeout } from "node:timers/promises";
import type { TurnReport } from "@slop-factory/voice";
import { chromium, type Page } from "playwright";
import { Desk } from "../fixture.ts";

const { METRICS_PORT, GRAFANA_PORT, VOICE_METRICS_PORT, SCREENSHOTS, REAL_CARDS } = process.env;
const store = `http://127.0.0.1:${METRICS_PORT}`;
const grafana = `http://127.0.0.1:${GRAFANA_PORT}`;
const file = resolve(import.meta.dirname, "../../deploy/monitoring/slop_voice_dashboard.json");

type Dashboard = { panels: { id: number; type: string; title: string; targets?: { refId: string; expr: string }[] }[] };
const dashboard: Dashboard = JSON.parse(readFileSync(file, "utf8"));
const panels = dashboard.panels.filter(({ type }) => type !== "row");

async function eventually<T>(what: string, read: () => Promise<T | undefined>): Promise<T> {
  let failure: unknown;
  for (const deadline = performance.now() + 45_000; performance.now() < deadline;) {
    try {
      const got = await read(); // oxlint-disable-line no-await-in-loop -- each read follows the last
      if (got !== undefined) return got;
    } catch (cause) {
      failure = cause; // it may still be starting
    }
    await setTimeout(200); // oxlint-disable-line no-await-in-loop -- the same
  }
  throw new Error(`never happened: ${what}`, { cause: failure });
}

async function call(url: string, body?: object) {
  const response = await fetch(url, body && { method: "POST", headers: { "Content-Type": "application/json" }, body: JSON.stringify(body) });
  if (!response.ok) throw new Error(`${url}: ${response.status} ${await response.text()}`);
  return response.json();
}

// Resolves once the store has this value for a series.
function stored(query: string, want: number) {
  return eventually(`${query} = ${want}`, async () => {
    const { data } = await call(`${store}/api/v1/query?nocache=1&query=${encodeURIComponent(query)}`);
    return Number(data.result[0]?.value[1]) === want ? true : undefined;
  });
}

// Two cards, as amdgpu has them in sysfs: one busy, and one at rest.
function madeUpCards() {
  const sys = mkdtempSync(join(tmpdir(), "sv-sys-"));
  const cards = [{ address: "0000:03:00.0", busy: 37, used: 6, total: 16 }, { address: "0000:12:00.0", busy: 0, used: 1, total: 4 }];
  for (const [i, { address, busy, used, total }] of cards.entries()) {
    const device = join(sys, "devices", address);
    const card = join(sys, "class/drm", `card${i}`);
    mkdirSync(join(device, `drm/renderD${128 + i}`), { recursive: true });
    mkdirSync(card, { recursive: true });
    symlinkSync(device, join(card, "device"));
    const files = { vendor: "0x1002", device: "0x7550", gpu_busy_percent: busy, mem_info_vram_used: used * 2 ** 30, mem_info_vram_total: total * 2 ** 30 };
    for (const [name, value] of Object.entries(files)) writeFileSync(join(device, name), `${value}\n`);
  }
  return sys;
}

const turn = (speechToPromptMs: number, replyToAudioMs: number, outcome: TurnReport["outcome"] = "spoken"): TurnReport =>
  ({ input: "push_to_talk", outcome, speechToPromptMs, agentWaitMs: 8000, replyToAudioMs });
// What voice adds is 1, 1.7 and 3 s, and one that counts for nothing.
const turns = [turn(600, 400), turn(900, 800), turn(1500, 1500), turn(200, 9000, "awaited_user")];

// Something of everything that the dashboard shows.
async function converse(desk: Desk) {
  const { page, server } = desk;
  await stored(`slop_voice_provider_state{kind="synthesis",state="failed"}`, 1);
  await server.restart();
  await stored("slop_voice_ready", 1);
  await desk.connect();
  await desk.status("Connected");
  for (const [i, report] of turns.entries()) {
    // oxlint-disable-next-line no-await-in-loop -- one after another
    await desk.talk(i + 1);
    await desk.event(`Transcript ${i + 1}`).waitFor(); // oxlint-disable-line no-await-in-loop -- as above
    assert.equal(await page.evaluate(t => window.reportTurn(t), report), true); // oxlint-disable-line no-await-in-loop -- as above
  }
  await desk.say("one two");
  await desk.event("Speech finished").waitFor();
  await desk.say("one [fail]");
  await desk.event("Speech failed").waitFor();
  await stored("slop_voice_browser_overhead_seconds_count{input='push_to_talk'}", 3);

  await server.restart();
  await desk.status("The connection was lost");
  await stored("slop_voice_ready", 1);
  // The new process starts from 0, which must be stored before it counts.
  await stored("sum(slop_voice_browser_turns_total)", 0);
  await page.getByLabel("Microphone").selectOption("Hands-free");
  await desk.button("Reconnect").click();
  await desk.status("Connected");
  await desk.button("Talk").click();
  await desk.event("Speaking").first().waitFor();
  await desk.say("word ".repeat(400));
  await desk.event("Speech interrupted").first().waitFor();
  await stored("slop_voice_reconnections_total", 1);
  await stored("slop_voice_interruptions_total", 1);
}

// As the documentation tells a person to.
async function importByHand(page: Page) {
  await call(`${grafana}/api/datasources`, { name: "Cluster metrics", type: "prometheus", access: "proxy", url: store, isDefault: true, jsonData: { timeInterval: "1s" } });
  await page.goto(`${grafana}/dashboard/import`);
  await page.locator("input[type=file]").setInputFiles(file);
  await page.getByRole("button", { name: "Import", exact: true }).click();
  await page.waitForURL(/\/d\/slop-voice\//);
}

type Frames = { schema: { fields: { type: string }[] }; data: { values: unknown[][] } }[];
type Results = Record<string, { error?: string; frames?: Frames }>;

// What each of a dashboard's queries got, by its panel.
async function watch(page: Page, url: string) {
  const got = new Map<number, Results>();
  page.on("response", response => void (async () => {
    const id = Number(response.request().headers()["x-panel-id"]);
    if (!response.url().includes("/api/ds/query") || !id) return;
    const { results }: { results: Results } = await response.json();
    got.set(id, { ...got.get(id), ...results });
  })().catch(() => { /* the page moved on */ }));
  await page.goto(url);
  return got;
}

const points = ({ frames = [] }: Results[string]) => frames.flatMap(({ schema, data }) =>
  schema.fields.flatMap(({ type }, i) => type === "number" ? data.values[i].filter(v => typeof v === "number") : []));

function panel(page: Page, title: string) {
  return page.getByRole("region", { name: title, exact: true });
}

async function shows(page: Page, title: string, ...wanted: RegExp[]) {
  let all: string[] = [];
  // Two panels are called Turns.
  const text = await eventually(title, async () => {
    all = await panel(page, title).allTextContents();
    return all.find(t => wanted.every(w => w.test(t)));
  }).catch(() => assert.fail(`${title} has no ${wanted.join(", ")}: ${JSON.stringify(all)}`));
  assert.doesNotMatch(text, /No data/);
}

async function open(t: TestContext) {
  const browser = await chromium.launch();
  t.after(() => browser.close());
  // Tall enough for all of it: a panel that is out of sight asks for nothing.
  const page = await browser.newPage({ viewport: { width: 1800, height: 2900 }, colorScheme: "dark" });
  page.setDefaultTimeout(60_000);
  return page;
}

void it("shows a conversation, scraped as the example has it, on the dashboard as imported", { timeout: 300_000 }, async t => {
  const cards = REAL_CARDS ? [] : ["--sys", madeUpCards()];
  await eventually("Grafana answers", () => call(`${grafana}/api/health`));
  const desk = await Desk.open(t, { metrics: `127.0.0.1:${VOICE_METRICS_PORT}`, flags: cards, microphone: [5, 1], broken: true });
  await converse(desk);
  const { data } = await call(`${store}/api/v1/targets`);
  assert.equal(data.activeTargets[0]?.health, "up");

  const page = await open(t);
  await importByHand(page);
  // It asks again by itself, as a bar shows only once its time is over.
  const got = await watch(page, `${grafana}/d/slop-voice/?from=now-5m&to=now&refresh=5s`);
  const empty = () => panels.flatMap(({ id, title, targets = [] }) => targets.flatMap(({ refId }) => {
    const result = got.get(id)?.[refId];
    return result && !result.error && points(result).length ? [] : [`${title} ${refId}: ${result?.error ?? "no data"}`];
  }));
  await eventually("every query has data", () => Promise.resolve(empty().length ? undefined : true)).catch(() => { /* told next */ });
  assert.deepEqual(empty(), []);
  await shows(page, "Voice", /✓ Ready/);
  await shows(page, "Turns", /Turns4$/);
  await shows(page, "Within 2.5 s", /67%/);
  await shows(page, "Within 1.5 s", /33%/);
  await shows(page, "Interruptions", /Interruptions 1$/);
  await shows(page, "Connections", /Reconnections ?1/);
  await shows(page, "Failures", /synthesis\s*internal\s*1/);
  if (!REAL_CARDS) {
    await shows(page, "Graphics card, busy", /Card 0 37%/, /Card 1 0%/);
    await shows(page, "Graphics card, memory", /Card 0 37\.5%/, /Card 1 25%/);
  }
  const table = await panel(page, "Against the targets").getByRole("row").allTextContents();
  assert.match(table.find(r => r.includes("All that voice adds"))!, /2\.50 s67%3$/);
  assert.equal(await page.getByText("No data", { exact: true }).count(), 0);

  if (!SCREENSHOTS) return;
  mkdirSync(SCREENSHOTS, { recursive: true });
  await page.screenshot({ path: join(SCREENSHOTS, "dashboard_dark.png") });
});
