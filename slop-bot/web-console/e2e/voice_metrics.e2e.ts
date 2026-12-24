import assert from "node:assert/strict";
import type { Page } from "playwright";
import type { TurnTiming } from "../src/voice/turn_times.ts";
import { eventually, scenario } from "./fixture.ts";
import { origin, voiceOrigin } from "./gateway.ts";
import { listenIn, talkingMicrophone } from "./slop_voice.ts";
import { Desk } from "./voice_desk.ts";

const marker = "MARKER";
// Each word of a reply is a note of a fifth of a second, so this one lasts.
const long = [marker, ..."word ".repeat(60).trim().split(" ")].join(" ");

declare global {
  interface Window {
    turns: TurnTiming[];
    // When the user last fell silent, and when the page was next heard.
    silentAt: number;
    heardAt: number;
  }
}

// What a page's own measurements see, and a clock that isn't the page's.
function timed(page: Page) {
  return page.addInitScript(() => {
    window.turns = [];
    window.addEventListener("slop-voice-turn", ({ detail }) => { window.turns.push(detail); });
    const look = () => {
      if (window.loudness() > 0.001) window.heardAt ||= performance.now();
      requestAnimationFrame(look);
    };
    requestAnimationFrame(look);
  });
}

// Watched is Console on a phone, and Slop Voice as monitoring sees it.
class Watched {
  readonly desk: Desk;
  // The streams the page has opened.
  streams = 0;

  constructor(desk: Desk) {
    this.desk = desk;
    desk.page.on("websocket", socket => { if (socket.url().startsWith(voiceOrigin.replace("https", "wss"))) this.streams++; });
  }

  get page() {
    return this.desk.page;
  }

  // A series, by its name without slop_voice_.
  async value(series: string) {
    const text = await this.desk.voice.scrape();
    assert.ok(!text.includes(marker), "nothing said is in a scrape");
    const line = text.split("\n").find(l => l.startsWith(`slop_voice_${series} `));
    assert.ok(line, series);
    return Number(line.split(" ").at(-1));
  }

  is(series: string, want: number) {
    return eventually(() => this.value(series), want);
  }

  button(name: string) {
    return this.page.getByRole("button", { name });
  }

  talk(on: boolean) {
    return this.page.evaluate(talking => {
      window.talk(talking);
      if (!talking) window.silentAt = performance.now();
      window.heardAt = 0;
    }, on);
  }

  audible(yes: boolean) {
    return this.page.waitForFunction(want => window.loudness() > 0.001 === want, yes);
  }

  async opens() {
    await this.page.goto(`${origin}/manage/?view=voice&chat=${this.desk.chat}`);
    await this.desk.tab.status("The microphone is off.");
  }
}

// The times that the page measured are those that passed, and the server has them.
async function measured(user: Watched, nth: number, input: string) {
  await user.page.waitForFunction(n => window.turns.length === n, nth);
  const { turn, passed } = await user.page.evaluate(() => ({ turn: window.turns.at(-1)!, passed: window.heardAt - window.silentAt }));
  assert.equal(turn.input, input);
  assert.equal(turn.outcome, "spoken");
  const { speechToPromptMs, agentWaitMs, replyToAudioMs, overheadMs } = turn;
  assert.ok(Math.abs(overheadMs! + agentWaitMs! - passed) < 500, `${JSON.stringify(turn)}, and ${passed} ms passed`);
  const label = `{input="${input}"}`;
  await user.is(`browser_overhead_seconds_count${label}`, 1);
  for (const [name, ms] of Object.entries({ speech_to_prompt: speechToPromptMs, agent_wait: agentWaitMs, reply_to_audio: replyToAudioMs, overhead: overheadMs })) {
    // oxlint-disable-next-line no-await-in-loop -- one after another
    const seconds = await user.value(`browser_${name}_seconds_sum${label}`);
    assert.ok(Math.abs(seconds * 1000 - ms!) <= 2, `${name}: ${seconds} s, not ${ms} ms`);
  }
}

async function holds(user: Watched) {
  const { tab } = user.desk;
  await user.opens();
  await user.talk(true);
  await tab.hold();
  await tab.sentSeconds(0.8);
  await user.talk(false);
  await user.page.mouse.up();
  await measured(user, 1, "push_to_talk");
  await user.is(`utterances_total{input="push_to_talk",outcome="transcribed"}`, 1);
  await user.is(`browser_turns_total{input="push_to_talk",outcome="spoken"}`, 1);
  assert.equal(await user.value("browser_synthesis_to_audio_seconds_count"), 1);
}

async function interrupts(user: Watched) {
  const { tab } = user.desk;
  await user.button("Start hands-free").tap();
  await tab.status(/^Listening$/);
  await user.talk(true);
  await tab.status("Hearing you");
  await tab.sends(1.6);
  await user.talk(false);
  await measured(user, 2, "hands_free");
  await user.audible(true);
  assert.equal(await user.value("interruptions_total"), 0);
  await user.talk(true);
  await tab.status("Hearing you");
  await user.is("interruptions_total", 1);
  await user.talk(false);
  await user.button("End hands-free").tap();
  await tab.status("The microphone is off.");
}

// Each stream is counted once, as what it was opened for.
async function reconnects(user: Watched) {
  assert.equal(await user.value(`streams_ended_total{reason="lost"}`), 0);
  assert.equal(await user.value("reconnections_total"), 0);
  // Ending hands-free began another session, whose stream takes the last one's place.
  await user.is(`sessions_total{input="push_to_talk"}`, 2);
  await user.is("active_streams", 1);
  user.desk.proxy.loseVoice();
  await user.is(`streams_ended_total{reason="lost"}`, 1);
  await user.is("reconnections_total", 1);
  await user.is("active_streams", 1);
  const sessions = await user.value(`sessions_total{input="push_to_talk"}`) + await user.value(`sessions_total{input="hands_free"}`);
  assert.equal(sessions + await user.value("reconnections_total") + await user.value("renewals_total"), user.streams);
  assert.equal(await user.value("renewals_total"), 0);
}

// A renewal is planned, so it is no loss.
async function renews(user: Watched) {
  const { desk } = user;
  await desk.voice.stop();
  await desk.voice.start([], { detectors: true, limits: ["--renew", "1s"] });
  await user.is("renewals_total", 2);
  assert.equal(await user.value("reconnections_total"), 1);
  assert.equal(await user.value(`streams_ended_total{reason="lost"}`), 0);
}

// The way in for voice isn't one for the metrics.
async function keepsApart({ page }: Watched) {
  const response = await page.goto(voiceOrigin + "/metrics");
  assert.equal(response?.status(), 404);
}

const steps: [string, (user: Watched) => Promise<void>][] = [
  ["times a held turn as it passed, on both sides", holds],
  ["times a hands-free one, and counts talking over it", interrupts],
  ["counts a loss and the way back from it", reconnects],
  ["counts a planned renewal as that alone", renews],
  ["doesn't give the metrics to the page's address", keepsApart],
];

await scenario("the metrics of a conversation on a phone", async (t, box) => {
  box.options.voice = { [origin]: voiceOrigin };
  const desk = await Desk.open(t, box, [talkingMicrophone, listenIn, timed]);
  desk.proxy.state.voice = await desk.voice.start([marker + " words.", long], { detectors: true });
  desk.chat = await desk.create("Review");
  const user = new Watched(desk);
  for (const [name, step] of steps) {
    let done = false;
    // oxlint-disable-next-line no-await-in-loop -- each goes on from the last
    await t.test(name, async () => {
      await step(user);
      done = true;
    });
    if (!done) break;
  }
  assert.deepEqual(desk.errors, []);
});
