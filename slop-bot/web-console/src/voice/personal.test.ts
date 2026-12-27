import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type { Choices, Speech, SpeechClass } from "@slop-factory/voice";
import { MemoryStore } from "@slop-factory/storage";
import { changing, cloudSummary, offered } from "../test/voice_choices";
import { idle, reply, said, VoiceBench } from "../test/voice";

let b: VoiceBench;
let kept: MemoryStore;
beforeEach(() => {
  vi.useFakeTimers({ now: new Date(2026, 0, 1, 12), toFake: ["setTimeout", "clearTimeout", "performance", "Date"] });
  kept = new MemoryStore();
  b = bench();
});
afterEach(() => {
  b.desk.leave();
  vi.useRealTimers();
});

function bench() {
  const made = new VoiceBench(kept);
  made.choices = offered();
  made.renewAfterMs = 3_600_000;
  made.chat.add({ id: "8", title: "Another" });
  return made;
}

type Speak = Speech & { kind: "speak"; playbackId: string; voice: string };
const speaks = () => b.stream.sent.filter((m): m is Speak => m.kind === "speak");
const last = () => speaks().at(-1)!;
const listening = () => b.stream.sent.findLast(m => m.kind === "set_listening");
const working = { working: true, turn: "10" };

// A prompt was said and the agent is on it.
async function atWork(text = "Fix it.") {
  await b.say(text);
  b.chat.update(working, [said("10", text)]);
}

// Time goes by on a connection that stays up.
async function pass(seconds: number) {
  for (let gone = 0; gone < seconds; gone += 5) {
    await b.stream.receive({ kind: "heartbeat" }); // oxlint-disable-line no-await-in-loop -- in step with the clock
    await vi.advanceTimersByTimeAsync(5000); // oxlint-disable-line no-await-in-loop
  }
}

const prepared = (playbackId: string, speechClass: SpeechClass) => b.stream.receive({ kind: "speech_prepared", playbackId, speechClass, fallback: "" });
const over = (playbackId: string, failure = "") => b.stream.receive({ kind: "playback_ended", playbackId, reason: failure ? "failed" : "finished", failure });

const setTime = async (hour: number, minute = 0) => {
  b.now = new Date(2026, 0, 1, hour, minute);
  await pass(60);
};

const stopped = () => b.stream.sent.flatMap(m => m.kind === "stop_playback" ? [m.playbackId] : []);
const progress = () => speaks().filter(({ source }) => source === "progress").map(({ text, noMilestone }) => [text, noMilestone]);
const says = (id: string, text: string) => b.chat.update(working, [reply(id, "10", text)]);

describe("a conversation's settings", () => {
  it("are its own, for how it is heard and spoken", async () => {
    await b.enter();
    b.desk.personalise({
      preset: "coach", verbosity: "detailed", tone: "formal", code: "described", rate: 1.5, names: ["Ana"], pronunciations: { nginx: "engine x" },
      voices: { kokoro: "michael", "cloud-voice": "verse" },
    });
    expect(listening()).toMatchObject({ profile: "", names: ["Ana"] });
    await atWork();
    b.chat.update({}, [reply("11", "10", "Done.")]);
    expect(last()).toMatchObject({
      text: "Done.", voice: "michael", rate: 1.5, pronunciations: { nginx: "engine x" }, profile: "",
      options: { preset: "coach", verbosity: "detailed", tone: "formal", code: "described", names: ["Ana"] },
    });
    b.desk.select("8");
    await b.settle();
    expect(listening()).toMatchObject({ profile: "", names: [] });
    expect(last()).toMatchObject({ text: "Now in Another.", voice: "", rate: 1, options: { preset: "concise", names: [] } });
    b.desk.select("7");
    await b.settle();
    expect(last()).toMatchObject({ voice: "michael", rate: 1.5 });
  });

  it("outlive a reload, and are undone by a reset", async () => {
    await b.enter();
    b.desk.personalise({ rate: 1.5 });
    b.desk.leave();
    b = bench();
    await b.enter();
    expect(b.state.personal.settings.rate).toBe(1.5);
    expect(b.state.personal.changed).toBe(true);
    b.desk.resetPersonal();
    expect(b.state.personal).toMatchObject({ settings: { rate: 1 }, changed: false });
  });

  it("are known though readiness was, before the page was shown", async () => {
    const stop = b.desk.readiness.subscribe(() => {});
    await b.settle();
    await b.enter();
    expect(b.state.personal.choices).toBeDefined();
    stop();
  });

  it("are waited for before the voice opens, so that the user is asked first", async () => {
    const answers: ((choices: Choices) => void)[] = [];
    b.transport.choices = () => new Promise(resolve => { answers.push(resolve); });
    b.desk.enter(b.page);
    b.desk.select("7");
    await b.settle();
    expect(b.state.readiness).toBeUndefined();
    expect(b.transport.streams).toHaveLength(0);
    for (const answer of answers) answer(offered());
    await b.settle();
    expect(b.transport.streams).toHaveLength(1);
  });

  it("don't keep the voice closed when what is offered can't be asked", async () => {
    b.transport.choices = () => Promise.reject(new Error("unavailable"));
    await b.enter();
    expect(b.state.readiness).toEqual({ status: "ready", handsFree: true });
  });

  it("begin as Slop Voice is configured", async () => {
    b.choices = { ...offered(), defaults: { options: { preset: "status_only" }, rate: 1.25, sensitivity: "low" } };
    await b.enter();
    b.desk.sample();
    expect(last()).toMatchObject({ rate: 1.25, options: { preset: "status_only" } });
  });

  it("don't ask for a voice that the service no longer has", async () => {
    await b.enter();
    b.desk.personalise({ voices: { kokoro: "gone" } });
    b.desk.sample();
    expect(last().voice).toBe("");
  });

  it("change nothing that is sent to the agent or shown", async () => {
    await b.enter();
    b.desk.personalise({ preset: "status_only" });
    await atWork("Go on.");
    b.chat.update({}, [reply("11", "10", "A long reply.")]);
    expect(b.chat.sent).toMatchObject([{ text: "Go on." }]);
    expect(b.state.messages.at(-1)!.text).toBe("A long reply.");
  });
});

describe("another service", () => {
  it("is used from the next words on, each kind by itself, and the conversation goes on", async () => {
    await b.enter();
    const { stream } = b;
    b.desk.personalise({ synthesis: "cloud-voice" });
    b.desk.allow();
    b.desk.sample();
    expect(last()).toMatchObject({ profile: "cloud-voice", consents: ["synthesis>cloud.example"] });
    expect(listening()).toMatchObject({ profile: "" });
    expect(b.stream).toBe(stream);
    expect(b.state.messages).toHaveLength(2);
  });

  it("is never put in place of one that is gone or down", async () => {
    await b.enter();
    b.desk.personalise({ transcription: "whisper" });
    b.choices = offered(changing("whisper", { state: "failed" }));
    b.desk.lookAgain();
    await b.settle();
    expect(b.state.personal.services.trouble).toEqual([{ kind: "transcription", name: "whisper", why: "failed" }]);
    b.desk.press();
    expect(b.microphones).toBe(0);
    b.choices = offered(all => all.filter(({ name }) => name !== "whisper"));
    b.desk.lookAgain();
    await b.settle();
    expect(b.state.personal.services.trouble[0].why).toBe("gone");
    expect(listening()).toMatchObject({ profile: "whisper" });
  });

  it("is found to be down when it fails", async () => {
    await b.enter();
    b.desk.personalise({ synthesis: "kokoro" });
    b.choices = offered(changing("kokoro", { state: "failed" }));
    b.desk.sample();
    await over(last().playbackId, "unreachable");
    await b.settle();
    expect(b.state.personal.services.trouble).toEqual([{ kind: "synthesis", name: "kokoro", why: "failed" }]);
  });

  it("lets a conversation talk while the default one is down", async () => {
    b.readiness = { status: "not_ready", components: [
      { kind: "transcription", state: "failed", reason: "x" }, { kind: "synthesis", state: "ready", reason: "" },
      { kind: "speech_detection", state: "ready", reason: "" }, { kind: "turn_detection", state: "ready", reason: "" }, { kind: "summary", state: "unconfigured", reason: "" },
    ] };
    b.choices = offered(all => changing("cloud-ears", { destination: undefined })(changing("whisper", { state: "failed" })(all)));
    b.desk.enter(b.page);
    b.desk.select("7");
    await b.settle();
    expect(b.transport.streams).toHaveLength(0);
    b.desk.personalise({ transcription: "cloud-ears" });
    expect(b.state.readiness).toEqual({ status: "ready", handsFree: true });
    await b.connect();
    await b.hold();
    expect(b.state.talk).toBe("listening");
  });
});

describe("another machine", () => {
  it("hears nothing until the user lets it", async () => {
    await b.enter();
    b.desk.personalise({ transcription: "cloud-ears" });
    b.desk.press();
    await b.settle();
    expect(b.microphones).toBe(0);
    expect(listening()).toMatchObject({ profile: "cloud-ears", consents: [] });
    b.desk.allow();
    expect(listening()).toMatchObject({ consents: ["transcription>cloud.example"] });
    await b.hold();
    expect(b.microphones).toBe(1);
  });

  it("stops hearing at once when it is no longer allowed", async () => {
    await b.enter();
    b.desk.personalise({ transcription: "cloud-ears" });
    b.desk.allow();
    await b.handsFree();
    expect(b.microphones).toBe(1);
    b.desk.disallow("transcription>cloud.example");
    expect(b.microphones).toBe(0);
    expect(listening()).toMatchObject({ consents: [] });
  });

  it("is asked about once for all conversations, and again when it changes", async () => {
    b.choices = offered(cloudSummary);
    await b.enter();
    const agreed = () => b.state.personal.services.destinations.map(({ consent, agreed: yes }) => [consent, yes]);
    expect(agreed()).toEqual([["summary>models.example", false]]);
    b.desk.allow();
    b.desk.select("8");
    await b.settle();
    expect(agreed()).toEqual([["summary>models.example", true]]);
    b.choices = offered(changing("local-model", { destination: { host: "other.example", relayed: false, consent: "summary>other.example" } }));
    b.desk.lookAgain();
    await b.settle();
    expect(agreed()).toEqual([["summary>other.example", false]]);
  });

  it("can be done without, and then isn't mentioned at every reply", async () => {
    b.choices = offered(cloudSummary);
    await b.enter();
    b.desk.goWithout();
    expect(b.state.personal.declined).toBe(true);
    await atWork();
    b.chat.update({}, [reply("11", "10", "Done.")]);
    await over(last().playbackId, "consent_needed");
    expect(b.state.notice).toBeUndefined();
    expect(b.state.told).toEqual([]);
    b.desk.readAloud("11");
    await over(last().playbackId, "consent_needed");
    expect(b.state.notice).toContain("haven’t allowed");
  });
});

describe("more detail", () => {
  it("says more of the last reply, by voice and by button, and tells the agent nothing", async () => {
    await b.enter();
    await atWork();
    b.chat.update({}, [reply("11", "10", "Done, with a table.")]);
    expect(last().options.moreDetail).toBeFalsy();
    await b.say("Give me more detail.");
    expect(last()).toMatchObject({ source: "reply", text: "Done, with a table.", options: { moreDetail: true } });
    b.desk.readAloud("11", { moreDetail: true });
    expect(last().options.moreDetail).toBe(true);
    expect(b.chat.sent).toHaveLength(1);
  });

  it("is of whichever reply was heard last", async () => {
    await b.enter();
    b.desk.readAloud("2");
    await atWork();
    b.chat.update({}, [reply("11", "10", "Done.")]);
    b.desk.readAloud("2");
    await b.say("More detail.");
    expect(last()).toMatchObject({ text: "Two findings are left.", options: { moreDetail: true } });
  });

  it("is for the agent when nothing was read aloud, or it says of what", async () => {
    await b.enter();
    await b.say("Give me more detail.");
    await b.say("Give me more detail about the migration.");
    expect(b.chat.sent.map(({ text }) => text)).toEqual(["Give me more detail.", "Give me more detail about the migration."]);
  });
});

describe("quiet hours", () => {
  const night = { quietHours: "22:00-07:00" };
  it("keep back warnings too, but not what the user asks for", async () => {
    await b.enter();
    b.desk.personalise(night);
    await setTime(22);
    expect(b.state.personal.quiet).toEqual({ until: "07:00" });
    await atWork();
    b.chat.update({}, [reply("11", "10", "Warning: the disk is full.")]);
    expect(speaks()).toEqual([]);
    expect(b.state.messages.at(-1)!.id).toBe("11");
    b.desk.readAloud("11");
    expect(last().text).toBe("Warning: the disk is full.");
  });

  // It is noon.
  const now = { quietHours: "11:00-13:00" };

  it("silence what is being said as they begin", async () => {
    await b.enter();
    await atWork();
    b.chat.update({}, [reply("11", "10", "A long reply.")]);
    b.desk.personalise(now);
    expect(stopped()).toEqual([last().playbackId]);
  });

  it("don't silence what the user asked for", async () => {
    await b.enter();
    b.desk.readAloud("2");
    b.desk.personalise(now);
    expect(stopped()).toEqual([]);
  });

  it("keep back a reply that waited for the user to finish talking", async () => {
    await b.enter();
    await atWork();
    await b.hold();
    b.chat.update({}, [reply("11", "10", "Done.")]);
    b.desk.personalise(now);
    b.desk.release();
    await b.written("");
    expect(b.spoken).toEqual([]);
  });

  it("end by themselves in the morning", async () => {
    b.now = new Date(2026, 0, 1, 23);
    b.settings.change("7", night);
    await b.enter();
    expect(b.state.personal.quiet).toBeDefined();
    await setTime(0, 30);
    expect(b.state.personal.quiet).toBeDefined();
    await setTime(7);
    expect(b.state.personal.quiet).toBeUndefined();
  });

  it("can be talked through once, and are back the next night", async () => {
    b.now = new Date(2026, 0, 1, 23);
    b.settings.change("7", night);
    await b.enter();
    b.desk.speakAnyway();
    await setTime(1);
    await atWork();
    b.chat.update({}, [reply("11", "10", "Done.")]);
    expect(last().text).toBe("Done.");
    await setTime(7);
    await setTime(22);
    expect(b.state.personal.quiet).toBeDefined();
  });
});

describe("progress", () => {
  it("is said once another message follows, or none does for a while", async () => {
    await b.enter();
    b.desk.personalise({ progress: "all" });
    await atWork();
    says("11", "Found it.");
    expect(progress()).toEqual([]);
    says("12", "Fixed it.");
    expect(progress()).toEqual([["Found it.", false]]);
    await over(last().playbackId);
    await vi.advanceTimersByTimeAsync(3000);
    expect(progress()).toEqual([["Found it.", false], ["Fixed it.", false]]);
    await over(last().playbackId);
    says("13", "Testing.");
    b.chat.update({}, []);
    expect(progress()).toHaveLength(2);
    expect(b.spoken).toEqual(["Testing."]);
  });

  it("has a milestone a minute at most, but always looks for what must be heard", async () => {
    await b.enter();
    await atWork();
    says("11", "One.");
    says("12", "Two.");
    await prepared(last().playbackId, "milestone");
    await over(last().playbackId);
    says("13", "Three.");
    expect(progress()).toEqual([["One.", false], ["Two.", true]]);
    await pass(60);
    says("14", "Four.");
    says("15", "Five.");
    expect(progress().slice(2)).toEqual([["Three.", true], ["Four.", false]]);
  });

  it("isn't used up by something that wasn't worth saying", async () => {
    await b.enter();
    await atWork();
    says("11", "One.");
    says("12", "Two.");
    await prepared(last().playbackId, "none");
    await over(last().playbackId);
    says("13", "Three.");
    expect(progress()).toEqual([["One.", false], ["Two.", false]]);
  });

  it("has no milestones when only what matters is wanted", async () => {
    await b.enter();
    b.desk.personalise({ progress: "important" });
    await atWork();
    says("11", "One.");
    says("12", "Two.");
    expect(progress()).toEqual([["One.", true]]);
  });

  it("gives way to the reply, but for what must be heard", async () => {
    await b.enter();
    b.desk.personalise({ progress: "all" });
    await atWork();
    says("11", "One.");
    says("12", "Warning: two.");
    const waiting = last().playbackId;
    b.chat.update({}, [reply("13", "10", "Done.")]);
    expect(b.stream.sent.filter(m => m.kind === "stop_playback")).toMatchObject([{ playbackId: waiting }]);
    expect(progress()).toEqual([["One.", false], ["One.", true], ["Warning: two.", true]]);
    expect(last()).toMatchObject({ source: "reply", text: "Done." });
  });

  it.each([["milestone", true], ["warning", false], ["failure", false]] as const)("that waits its turn gives way to the reply: %s, %s", async (kind, givesWay) => {
    await b.enter();
    await atWork();
    b.desk.readAloud("2");
    says("11", "One.");
    says("12", "Two.");
    const waiting = last().playbackId;
    await prepared(waiting, kind);
    b.chat.update({}, [reply("13", "10", "Done.")]);
    expect(stopped()).toEqual(givesWay ? [waiting] : []);
    expect(progress().filter(([text]) => text === "One.")).toHaveLength(1);
  });

  it("is let finish when the reply comes while it is heard", async () => {
    await b.enter();
    await atWork();
    says("11", "One.");
    says("12", "Two.");
    await prepared(last().playbackId, "milestone");
    b.chat.update({}, [reply("13", "10", "Done.")]);
    expect(stopped()).toEqual([]);
  });

  it("tells of a failed turn, and of the words before it", async () => {
    await b.enter();
    await atWork();
    b.chat.update({}, [reply("11", "10", "Error: no space."), reply("12", "10", "Turn failed.", "system")]);
    expect(progress()).toEqual([["Error: no space.", true]]);
    expect(b.spoken).toEqual(["Turn failed."]);
  });

  it("is nobody's when the turn wasn't begun here, or came while disconnected", async () => {
    await b.enter();
    b.chat.update({ ...idle, working: true, turn: "9" }, [said("9", "Typed."), reply("11", "9", "One."), reply("12", "9", "Two.")]);
    await atWork();
    b.chat.give({ kind: "status", status: "reconnecting" });
    says("13", "Three.");
    b.chat.give({ kind: "status", status: "live" });
    says("14", "Four.");
    expect(progress()).toEqual([]);
  });

  it("is kept to the conversation it is from", async () => {
    await b.enter();
    b.desk.personalise({ progress: "all" });
    await atWork();
    says("11", "One.");
    b.desk.select("8");
    await b.settle();
    await vi.advanceTimersByTimeAsync(5000);
    expect(progress()).toEqual([]);
  });
});
