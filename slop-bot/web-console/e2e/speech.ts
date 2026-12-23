import assert from "node:assert/strict";
import type { Page } from "playwright";

interface AudioScript {
  say: (text: string) => void;
  end: () => void;
  deny: () => void;
  last: string;
  recording: boolean;
}

declare global {
  interface Window {
    audioScript: AudioScript;
  }
}

function install() {
  const devices: { mic?: EventTarget } = {};
  let playback: EventTarget;
  window.audioScript = {
    recording: false,
    last: "",
    say(text) {
      const results = [{ isFinal: true, 0: { transcript: text } }];
      devices.mic!.dispatchEvent(Object.assign(new Event("result"), { results, resultIndex: 0 }));
    },
    end() { playback.dispatchEvent(new Event("end")); },
    deny() { devices.mic!.dispatchEvent(Object.assign(new Event("error"), { error: "not-allowed" })); },
  };
  class Recognition extends EventTarget {
    start() {
      devices.mic = this;
      window.audioScript.recording = true;
      this.dispatchEvent(new Event("start"));
    }
    abort() { window.audioScript.recording = false; }
  }
  class Utterance extends EventTarget {
    text: string;
    constructor(text: string) { super(); this.text = text; }
  }
  const synthesis = Object.assign(new EventTarget(), {
    speak(item: Utterance) {
      if (window.audioScript.recording) throw new Error("Microphone open during playback");
      playback = item;
      window.audioScript.last = item.text;
      item.dispatchEvent(new Event("start"));
    },
    cancel() { window.audioScript.last = ""; },
    getVoices: () => [],
  });
  Object.defineProperties(window, {
    SpeechRecognition: { value: Recognition },
    SpeechSynthesisUtterance: { value: Utterance },
    speechSynthesis: { value: synthesis },
  });
}

export async function audio(page: Page) {
  await page.addInitScript(install);
  const button = (name: string) => page.getByRole("button", { name, exact: true });
  const say = (text: string) => page.evaluate(value => window.audioScript.say(value), text);
  const end = () => page.evaluate(() => window.audioScript.end());
  const recording = () => page.getByText("Recording", { exact: true }).waitFor();
  async function open() {
    await button("Speech").press("Enter");
    await page.getByLabel(/Allow the browser/).check();
  }
  async function listen() {
    await button("Hands-free").click();
    await recording();
  }
  async function spoken(pattern: RegExp) {
    await page.waitForFunction(source => new RegExp(source).test(window.audioScript.last), pattern.source);
    assert.equal(await page.evaluate(() => window.audioScript.recording), false);
  }
  return { open, listen, say, end, spoken, recording, button };
}

export async function globalSpeech(page: Page, script: Awaited<ReturnType<typeof audio>>) {
  const { open, listen, say, end, spoken, recording, button } = script;
  const field = page.getByLabel("Message", { exact: true });
  await open();
  await button("Dictate").click();
  await page.evaluate(() => window.audioScript.deny());
  await page.getByText(/Microphone access denied/).waitFor();
  await listen();
  await say("Status?");
  await spoken(/global chat 1.*need attention/);
  await say("message echo");
  await button("Interrupt and listen").click();
  await end();
  await recording();
  await say("cancel");
  await page.getByText("Microphone off").waitFor();
  assert.equal(await field.inputValue(), "");
  await button("Dictate").click();
  await say("First draft");
  await say("Repeated");
  assert.equal(await field.inputValue(), "First draft");
  await field.press("Enter");
  await button("Review message").click();
  await spoken(/Send to global chat 1.*First draft/);
  assert.equal(await button("Confirm message").isEnabled(), false);
  await end();
  await field.fill("Edited draft");
  assert.equal(await button("Confirm message").count(), 0);
  await page.getByText("Playback settings", { exact: true }).click();
  await page.getByLabel("Read new replies automatically").check();
  await button("Review message").click();
  await spoken(/Edited draft/);
  await end();
  await button("Confirm message").click();
  await spoken(/echo:Edited draft/);
  await end();
  await listen();
  await page.context().setOffline(true);
  await page.locator('[data-status="Offline"]').waitFor();
  await say("message offline");
  await page.context().setOffline(false);
  await open();
  await listen();
  await page.getByRole("link", { name: "Chat history" }).click();
  await say("message late");
  await page.getByRole("link", { name: /Global chat/ }).click();
  await button("Speech").waitFor();
  assert.equal(await field.inputValue(), "");
  await field.fill("Keyboard still works");
  await field.press("Enter");
  await page.getByText(/echo:Keyboard still works/).waitFor();
  assert.equal(await page.locator('article[data-kind="assistant"]').count(), 2);
}

export async function decisionSpeech(page: Page, script: Awaited<ReturnType<typeof audio>>, id: string) {
  const { open, listen, say, end, spoken, recording, button } = script;
  await open();
  await listen();
  await say("read decision");
  await spoken(new RegExp("Ticket 1, question " + id + ".*Which colour.*Blue"));
  assert.equal(await page.locator("main .scroll").evaluate(el => el.scrollWidth <= el.clientWidth), true);
  async function ambiguous(phrase: string) {
    await end();
    await recording();
    await say(phrase);
    await spoken(/Please repeat/);
    assert.equal(await button("Confirm answer").count(), 0);
  }
  await ambiguous("hey");
  await ambiguous("A");
  await ambiguous("answer A");
  await ambiguous("confirm");
  await end();
  await recording();
  await say("answer green");
  await spoken(/question .*green/);
  await button("Cancel review").tap();
  await end();
  await page.getByLabel("Answer draft").fill("");
  await listen();
  await say("answer Blue");
  await say("answer Red");
  await spoken(new RegExp("Send answer to worker .*ticket 1, question " + id + ".*Blue"));
  assert.equal(await button("Confirm answer").isEnabled(), false);
  await end();
  await end();
}
