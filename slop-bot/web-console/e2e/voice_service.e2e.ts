import assert from "node:assert/strict";
import { createHash, randomBytes, randomUUID } from "node:crypto";
import { once } from "node:events";
import { readdirSync, writeFileSync } from "node:fs";
import { createServer } from "node:http";
import { join } from "node:path";
import type { Page } from "playwright";
import { eventually, scenario, type Fixture } from "./fixture.ts";
import { origin, voiceOrigin } from "./gateway.ts";
import { CloudVoice } from "./slop_voice.ts";
import { Desk, follow, type Step } from "./voice_desk.ts";

const key = randomBytes(32).toString("hex");
const pasted = "canary-pasted-" + randomUUID();
const downloadToken = "canary-token-" + randomUUID();
const cloud = new CloudVoice();
const weights = randomBytes(300_000);
const secret = ["admin_secret_file: admin-secret"];
const kokoro = "local: {adapter: kokoro, model: kokoro, voices: [bf_emma]}";
let settings: string[] = [];
// Everything that Slop Voice sent the browser, and every key it was sent.
const received: Promise<string>[] = [];
const urls: string[] = [];

const downloads = createServer((_, response) => { response.end(weights); });

const region = (page: Page, name: string) => page.getByRole("region", { name, exact: true });
const button = (page: Page, name: string) => page.getByRole("button", { name, exact: true });

async function unlock(page: Page, given = key) {
  await page.getByLabel("Admin key").fill(given);
  await button(page, "Open").tap();
}

async function openPage({ page }: Desk) {
  await page.goto(`${origin}/manage/?view=settings`);
  await page.getByRole("link", { name: "Look after Slop Voice" }).tap();
}

// Waits for what was asked for to end, and clears it away.
async function ended(page: Page, title: string) {
  const bar = region(page, "Jobs");
  await bar.getByText(title).waitFor();
  const said = await bar.innerText();
  await button(page, "Dismiss").tap();
  return said;
}

async function command(desk: Desk, ...args: string[]) {
  const { failed, stdout, stderr } = await desk.voice.cli(...args);
  assert.ok(!failed, stderr);
  return stdout;
}

interface Listed { model: string; state: string; selected_by?: string[] }
async function listed(desk: Desk): Promise<Listed[]> {
  return JSON.parse(await command(desk, "model", "list", "--json")).models;
}
const stateOf = async (desk: Desk, name: string) => (await listed(desk)).find(({ model }) => model === name)?.state;

async function off(desk: Desk) {
  const { page, voice, proxy } = desk;
  await openPage(desk);
  await page.getByRole("heading", { name: "Administration is off" }).waitFor();
  assert.equal(await page.getByLabel("Admin key").count(), 0);
  await voice.stop();
  voice.write("admin-secret", key);
  proxy.state.voice = await voice.start(["Summarise the review.", "And the tests?", "Still here?"], { settings });
  await page.getByLabel("Admin key").waitFor();
}

async function locked({ page }: Desk) {
  await unlock(page, "0".repeat(64));
  await page.getByText("Slop Voice didn’t take that key.").waitFor();
  assert.equal(await region(page, "Health").count(), 0);
  await unlock(page);
  await region(page, "Health").getByText("Voice can be used.").waitFor();
}

async function sameAsTheCommandLine(desk: Desk) {
  const { page } = desk;
  const models = region(page, "Models");
  await models.getByRole("heading", { name: /^mine/ }).waitFor();
  const shown = await models.getByRole("listitem").allInnerTexts();
  const wanted = await listed(desk);
  assert.ok(wanted.length > 3);
  for (const { model, state } of wanted) {
    const row = shown.find(text => text.startsWith(model + " "));
    assert.ok(row?.toLowerCase().startsWith(`${model} ${state}`), `${model}: ${row}`);
  }
  const cards: { number: number }[] = JSON.parse(await command(desk, "model", "devices", "--json"));
  await region(page, "Graphics cards").getByText(cards.length ? /^gpu:\d+$/ : /There are none/).first().waitFor();
  assert.equal(await region(page, "Graphics cards").getByText(/^gpu:\d+$/).count(), cards.length);
  const checked = await command(desk, "config", "check");
  assert.match(checked, /synthesis: scripted/);
  assert.match(await region(page, "Speaking").innerText(), /scripted none · In use/);
}

async function installs(desk: Desk) {
  const { page } = desk;
  await button(page, "Install mine").tap();
  assert.match(await ended(page, "Install of mine: done"), /mine: installed/);
  await button(page, "Verify mine").waitFor();
  assert.equal(await stateOf(desk, "mine"), "installed");
  assert.match(await command(desk, "config", "check"), /synthesis: scripted/);
  assert.equal(await region(page, "Speaking").getByText("In use").count(), 1);
}

async function repairs(desk: Desk, home: string) {
  const { page } = desk;
  const store = join(home, "slop-voice/.local/share/slop-voice/models");
  const file = readdirSync(store, { recursive: true, encoding: "utf8" }).find(name => name.endsWith("model.bin"))!;
  writeFileSync(join(store, file), Buffer.alloc(weights.length));
  await button(page, "Verify mine").tap();
  assert.match(await ended(page, "Verification of mine: failed"), /its files are damaged/);
  assert.ok((await desk.voice.cli("model", "verify", "mine")).failed);
  await button(page, "Install again mine").tap();
  await ended(page, "Install of mine: done");
  assert.match(await command(desk, "model", "verify", "mine"), /mine: intact/);
}

async function changesVoice(desk: Desk) {
  const { page, tab, voice, chat } = desk;
  await page.goto(`${origin}/manage/?view=voice&chat=${chat}`);
  await tab.utter();
  await eventually(async () => tab.spoken.at(-1), "echo:Summarise the review.");
  assert.equal(cloud.asked.length, 0);

  voice.configure({ cloud, speaks: "cloud", settings });
  await openPage(desk);
  await unlock(page);
  await button(page, "Check the file").tap();
  const configuration = region(page, "Configuration");
  await configuration.getByText("Speaking: scripted → cloud").waitFor();
  await configuration.getByText(/^Speaking, cloud: The words to be spoken go through 127\.0\.0\.1/).waitFor();
  assert.equal(await region(page, "Speaking").getByText("cloud").count(), 0);
  await button(page, "Reload").tap();
  const said = await ended(page, "Reload: done");
  assert.match(said, /Writing down: unchanged, scripted/);
  assert.match(said, /Speaking: now cloud/);
  await region(page, "Speaking").getByText("speech-1 · In use").waitFor();

  await page.goto(`${origin}/manage/?view=voice&chat=${chat}`);
  await button(page, "Allow").tap();
  await tab.utter();
  await eventually(async () => cloud.asked.length, 1);
  assert.match(cloud.asked[0].input, /echo:And the tests\?/);
  assert.deepEqual(await desk.prompts(), ["Summarise the review.", "And the tests?"]);
}

async function failsToLoad(desk: Desk) {
  const { page, tab, voice, chat } = desk;
  voice.configure({ cloud, speaks: "local", speakers: kokoro, settings });
  await openPage(desk);
  await unlock(page);
  await button(page, "Check the file").tap();
  await button(page, "Reload").tap();
  assert.match(await ended(page, "Reload: failed"), /local \(Speaking\): .*isn’t installed/);
  const same = await voice.cli("config", "reload");
  assert.ok(same.failed);
  assert.match(same.stderr, /not reloaded, so the service goes on as it was/);
  await region(page, "Speaking").getByText("speech-1 · In use").waitFor();

  await page.goto(`${origin}/manage/?view=voice&chat=${chat}`);
  await tab.utter();
  await eventually(async () => cloud.asked.length, 2);
  assert.match(cloud.asked[1].input, /echo:Still here\?/);
}

async function invalid(desk: Desk) {
  const { page, voice } = desk;
  voice.configure({ cloud, speaks: "cloud", settings: [...settings, `log_level: ${pasted}`] });
  await openPage(desk);
  await unlock(page);
  // Asked by the page itself, as the models can't be told from such a file.
  await region(page, "Models").getByText(/the models can’t be told/).waitFor();
  await region(page, "Configuration").getByText("log_level").waitFor();
  assert.equal(await button(page, "Reload").count(), 0);
  assert.ok((await voice.cli("config", "check")).failed);
  voice.configure({ cloud, speaks: "cloud", settings });
}

async function removes(desk: Desk) {
  const { page } = desk;
  await page.getByRole("link", { name: "Back to settings" }).tap();
  await page.getByRole("link", { name: "Look after Slop Voice" }).tap();
  // Still open: the key lasts as long as the page.
  await button(page, "Remove mine").tap();
  assert.equal(await stateOf(desk, "mine"), "installed");
  await button(page, "Delete").tap();
  await ended(page, "Removal of mine: done");
  await button(page, "Install mine").waitFor();
  assert.equal(await stateOf(desk, "mine"), "not installed");
}

async function keepsSecrets({ page }: Desk) {
  const stored = await page.evaluate(async () => JSON.stringify([
    Object.entries(localStorage), Object.entries(sessionStorage), document.cookie, location.href, await indexedDB.databases(),
  ]));
  const all = [stored, ...urls, await page.content(), ...await Promise.all(received)].join("\n");
  assert.match(all, /speech-1/);
  assert.match(all, /log_level/);
  for (const hidden of [key, cloud.key, pasted, downloadToken, "admin-secret", "slop-voice/key"]) assert.ok(!all.includes(hidden), hidden + " reached the browser");
  await page.reload();
  await page.getByLabel("Admin key").waitFor();
}

await scenario("looking after Slop Voice from Console on a phone", async (t, box: Fixture) => {
  box.options.voice = { [origin]: voiceOrigin };
  await cloud.start();
  t.after(() => cloud.stop());
  downloads.listen(0, "127.0.0.1");
  await once(downloads, "listening");
  t.after(() => { downloads.close(); });
  const address = downloads.address();
  assert.ok(address && typeof address === "object");
  const mine = {
    kind: "synthesis", adapter: "scripted", licence: "MIT", voices: ["low"], devices: ["cpu"],
    files: [{ name: "model.bin", url: `http://127.0.0.1:${address.port}/model.bin?token=${downloadToken}`, size: weights.length, sha256: createHash("sha256").update(weights).digest("hex") }],
  };
  const custom = `models: ${JSON.stringify({ mine })}`;
  settings = [...secret, custom];
  const desk = await Desk.open(t, box);
  desk.proxy.state.voice = await desk.voice.start([], { settings: [custom] });
  desk.page.on("request", request => { urls.push(request.url()); });
  desk.page.on("response", response => {
    if (response.url().startsWith(voiceOrigin)) received.push(response.body().then(body => body.toString("latin1"), () => ""));
  });
  desk.chat = await desk.create("Review");
  const steps: Step[] = [
    ["says that administration is off, and notices when it is on", off],
    ["opens to the right key alone", locked],
    ["shows the models, cards and profiles that the command line does", sameAsTheCommandLine],
    ["installs a model without using it", installs],
    ["finds a damaged model and repairs it", d => repairs(d, box.home)],
    ["changes the voice in the middle of a conversation, and not the ears", changesVoice],
    ["goes on as it was when a model can't be loaded", failsToLoad],
    ["says where the file is wrong, and not what it says there", invalid],
    ["removes a model once told twice", removes],
    ["leaves no secret in the browser, and forgets the key on a reload", keepsSecrets],
  ];
  await follow(t, desk, steps);
});
