import assert from "node:assert/strict";
import { describe, it } from "node:test";
import { Desk, origin, plain } from "./fixture.ts";

const long = "word ".repeat(400);

await describe("who may use voice", { concurrency: 4 }, () => {
  void it("nobody gets in without signing in", async t => {
    const desk = await Desk.open(t);
    await desk.page.goto(origin);
    await desk.page.context().clearCookies();
    await desk.button("Connect").click();
    await desk.status("refused this page");
  });

  void it("the secret is the gateway's to give", async t => {
    const desk = await Desk.open(t, { secret: "correct-horse-battery-staple" });
    await desk.connect();
    await desk.status("refused this page");
    desk.gateway.secret = "wrong";
    const answered = desk.page.waitForResponse("**/GetReadiness");
    await desk.button("Connect").click();
    assert.equal((await answered).status(), 401);
    await desk.status("refused this page");
    desk.gateway.secret = "correct-horse-battery-staple";
    await desk.button("Connect").click();
    await desk.status("Connected");
    await desk.server.stop();
    assert.doesNotMatch(desk.server.log, /correct-horse/);
  });

  void it("a page that isn't listed is refused, at its own address and at another", async t => {
    const desk = await Desk.open(t, { origins: ["https://elsewhere.example.test"] });
    await desk.connect();
    await desk.status("refused this page");
    // The browser hides another address's refusal from the page.
    await desk.connect(`http://${plain}/?voice=${origin}`);
    await desk.status("can't be reached");
  });

  void it("both of the home's addresses work, and plain http explains its missing microphone", async t => {
    const desk = await Desk.open(t, { origins: [origin, `http://${plain}`] });
    await desk.connect();
    await desk.status("Connected");
    await desk.button("Disconnect").click();
    await desk.connect(`http://${plain}`);
    await desk.status("Connected");
    await desk.page.getByText("only on a secure page").waitFor();
    assert.equal(await desk.button("Talk").isDisabled(), true);
    await desk.say("one");
    await desk.event("About to say: reply").waitFor();
    await desk.event("Speech finished").waitFor();
  });
});

await describe("how a conversation goes", { concurrency: 4 }, () => {
  void it("a conversation through the gateway keeps and leaks nothing", async t => {
    const desk = await Desk.open(t, { microphone: [5] });
    await desk.connect();
    await desk.status("Connected");
    await desk.talk(1);
    await desk.event(/Transcript 1: heard \d+\.\d seconds/).waitFor();
    await desk.say("marmalade parliament");
    await desk.event("Speech finished").waitFor();
    await desk.button("Disconnect").click();
    await desk.status("Not connected");
    assert.deepEqual([...desk.asked], [new URL(origin).host]);
    await desk.server.stop();
    assert.doesNotMatch(desk.server.log, /marmalade|parliament|heard/);
    assert.deepEqual(desk.server.written(), []);
  });

  void it("speech stops at once, and the next is still said", async t => {
    const desk = await Desk.open(t);
    await desk.connect();
    await desk.status("Connected");
    await desk.say(long);
    await desk.button("Stop").click();
    await desk.event("Speech stopped").waitFor();
    await desk.say("one");
    await desk.event("Speech finished").waitFor(); // not after the 80 seconds of the first
    assert.equal(await desk.event("Speech").count(), 2);
  });

  void it("a failing engine is reported by its reason alone", async t => {
    const desk = await Desk.open(t);
    await desk.connect();
    await desk.status("Connected");
    await desk.say("marmalade [fail]");
    await desk.event("Speech failed: internal").waitFor();
    await desk.say("one");
    await desk.event("Speech finished").waitFor();
    await desk.server.stop();
    assert.doesNotMatch(desk.server.log, /marmalade/);
  });

  void it("a cut connection says so, lets the microphone go and can be made again", async t => {
    const desk = await Desk.open(t);
    await desk.connect();
    await desk.status("Connected");
    await desk.button("Talk").click();
    await desk.event("Listening").waitFor();
    await desk.say(long);
    desk.gateway.cut();
    await desk.status("The connection was lost");
    await desk.event("Utterance 1 failed: disconnected").waitFor();
    await desk.event("Speech failed: disconnected").waitFor();
    await desk.button("Reconnect").click();
    await desk.status("Connected");
    await desk.say("one");
    await desk.event("Speech finished").waitFor();
  });

  void it("a connection that goes quiet is lost", async t => {
    const desk = await Desk.open(t, { flags: ["--heartbeat", "1s"] });
    await desk.connect();
    await desk.status("Connected");
    desk.gateway.stall();
    await desk.status("The connection was lost");
  });

  void it("a server that stops says so", async t => {
    const desk = await Desk.open(t);
    await desk.connect();
    await desk.status("Connected");
    await desk.server.stop();
    await desk.status("The connection was lost");
  });

  void it("a conversation outlives its stream", async t => {
    const desk = await Desk.open(t, { flags: ["--renew", "1s", "--stream", "3s"], microphone: [5] });
    await desk.connect();
    await desk.status("Connected");
    await desk.talk(1);
    await desk.event("Transcript 1: heard").waitFor();
    await desk.event("Moved to a new stream").first().waitFor();
    await desk.talk(2);
    await desk.event("Transcript 2: heard").waitFor();
    await desk.status("Connected");
  });
});

await describe("an open microphone", { concurrency: 4 }, () => {
  void it("hands-free hears a turn end, but not at a pause for thought", async t => {
    // The scripted engine takes less than 1.5 seconds for an unfinished turn.
    const desk = await Desk.open(t, { microphone: [0.6, 0.5, 1, 1.5] });
    await desk.connect(origin, "Hands-free");
    await desk.button("Talk").click();
    await desk.event("Speaking 1").waitFor();
    await desk.event("Turn 1 ended").waitFor();
    await desk.event(/Transcript 1: heard [2-9]\.\d seconds/).waitFor();
    await desk.event(/It had [1-9]\d{2,3} ms of speech at -\d+ dB/).waitFor();
    await desk.event("Speaking 2").waitFor();
    await desk.button("Discard").click();
    await desk.event("Discarded 2").waitFor();
    assert.equal(await desk.event("Transcript 2").count(), 0);
    await desk.server.stop();
    assert.doesNotMatch(desk.server.log, /heard/);
    assert.deepEqual(desk.server.written(), []);
  });

  void it("talking silences speech within a fifth of a second, unless that is turned off", async t => {
    const desk = await Desk.open(t, { microphone: [1.6, 1.2] });
    await desk.connect(origin, "Hands-free");
    await desk.status("Connected");
    await desk.page.getByLabel("Interrupting speech by talking").selectOption("off");
    await desk.button("Talk").click();
    await desk.event("Speaking 1").waitFor();
    await desk.say("word ".repeat(15));
    await desk.event("Speech finished").waitFor();
    assert.equal(await desk.event("Speech interrupted").count(), 0);
    await desk.event(/heard up to -\d+ dB/).waitFor();
    await desk.page.getByLabel("Interrupting speech by talking").selectOption("normal");
    for (const nth of [0, 1, 2]) {
      await desk.say(long); // oxlint-disable-line no-await-in-loop -- one after another
      await desk.event("Speech interrupted, silent in").nth(nth).waitFor(); // oxlint-disable-line no-await-in-loop -- as above
    }
    await desk.server.stop();
    // From when the server heard someone to when the page was silent. A
    // machine that is busy may be late now and then, but not each time.
    const took = [...desk.server.log.matchAll(/silent_after=(\d+)ms/g)].map(([, ms]) => Number(ms));
    assert.ok(took.length >= 3 && Math.min(...took) < 200, `silent after ${took.join(", ")} ms`);
  });

  void it("says whether it is listening, and compares the ways to set the input level", async t => {
    const desk = await Desk.open(t, { microphone: [1.6, 1.2] });
    await desk.connect(origin + "/?part=2400", "Hands-free");
    await desk.status("Connected");
    await desk.page.getByText("The microphone is OFF.").waitFor();
    await desk.say("one");
    await desk.page.getByRole("alert").filter({ hasText: "talking over this can't work" }).waitFor();
    await desk.event("Speech finished").waitFor();
    await desk.page.getByLabel("Text to speak").fill(long);
    await desk.button("Guided test").click();
    await desk.page.getByText("The microphone is ON.").waitFor();
    // The microphone here is never quiet for long.
    await desk.event(/set by the browser: your voice was -\d+ dB before, .* (interrupted it|repeat the test)/).waitFor();
    await desk.event(/left alone: your voice was -\d+ dB before, .* (interrupted it|repeat the test)/).waitFor();
    await desk.page.getByText("The microphone is OFF.").waitFor();
    await desk.button("Talk").click();
    // Newest first. The library's own default leaves the input level alone.
    assert.match((await desk.event("Listening, with").first().textContent())!, /echoCancellation, noiseSuppression$/);
  });

  void it("a dictation goes on through its pauses until it is ended", async t => {
    const desk = await Desk.open(t, { microphone: [0.6, 1.2], flags: ["--renew", "2s"] });
    await desk.connect(origin, "Dictation");
    await desk.button("Talk").click();
    await desk.event("Transcript 1").waitFor();
    await desk.event("Moved to a new stream").first().waitFor();
    await desk.event("Transcript 3").waitFor();
    assert.equal(await desk.event("Turn").count(), 0);
    await desk.button("Done talking").click();
    await desk.event(/Turn \d ended/).waitFor();
  });
});
