import { chromium } from "playwright";
import { Rig, talkedOver } from "./rig.ts";
import { samples } from "./scores.ts";

// Times hands-free turns on the real Voice page, in a phone-sized Chromium or
// on a real phone:
//
//   latency.ts CLIPS RESULTS [turns]
//   latency.ts CLIPS RESULTS --phone CONSOLE VOICE
//   DEVICE=cpu uses the models for a processor, DATA another data directory
//   GO=<file> has a phone that was started wait until the file is there
//   AGENT=thinking has one that takes 3 s, AGENT=slow one that takes 17 s
//   SIGNALS=off turns off the tone and the words, to compare
//   LAN=<this machine's address> adds plain HTTP there for a phone, with no password
const [clips, results, how = "20", consoleAddress, voiceAddress] = process.argv.slice(2);
const phone = how === "--phone" ? { console: consoleAddress, voice: voiceAddress, lan: process.env.LAN } : undefined;
const rig = new Rig({ clips, results, phone, device: process.env.DEVICE, data: process.env.DATA, go: process.env.GO });

async function inChromium() {
  const browser = await chromium.launch({ args: ["--autoplay-policy=no-user-gesture-required"] });
  const context = await browser.newContext({ viewport: { width: 360, height: 720 }, isMobile: true, hasTouch: true });
  const page = await context.newPage();
  page.on("pageerror", error => console.error("page:", error.message));
  const chat = process.env.AGENT ? await rig.create("Acceptance", `acceptance/${process.env.AGENT}`) : rig.chat;
  if (process.env.SIGNALS === "off") {
    await page.addInitScript(id => { localStorage.setItem("slop-bot.voice.conversations", JSON.stringify([[id, { signals: false }]])); }, chat);
  }
  await page.goto(rig.address + rig.page(`latency:${how}:${process.env.FROM ?? 0}`, chat));
  await page.getByRole("button", { name: "Start hands-free" }).tap({ timeout: 90_000 });
  // What the page showed when a clip led to no turn.
  if (process.env.SHOTS) rig.onResult = result => { if (!result.spoke) void page.screenshot({ path: `${process.env.SHOTS}/${result.clip}.png` }); };
  await rig.finished;
  await browser.close();
}

try {
  await rig.start();
  if (phone) {
    console.log(`Open ${phone.console}/acceptance/ on the phone. Ctrl-C ends it and removes everything.`);
    if (process.env.LAN) console.log(`Plain HTTP: http://${process.env.LAN}:7862/`);
    await new Promise(done => { for (const signal of ["SIGINT", "SIGTERM"]) process.once(signal, done); });
  } else {
    await inChromium();
  }
  // Every turn is in these, the few that can't be told apart above too.
  const totals = [...samples(await rig.voice.scrape())].filter(([series, value]) => value && /^slop_voice_(server|browser)_/.test(series));
  rig.record({ kind: "totals", totals: Object.fromEntries(totals) });
  rig.record({ kind: "interruptions", silentAfterMs: talkedOver(rig.voice.log) });
} finally {
  await rig.close();
}
