import type { Meta, StoryObj } from "@storybook/react-vite";
import { expect, waitFor } from "storybook/test";
import type { VoiceBench } from "../../test/voice";
import { VoiceExample } from "../../test/voice_example";
import { offered } from "../../test/voice_choices";
import { parameters, phone, shortPhone, type SetBench } from "../../test/voice_setup";

export default {
  title: "Workspace/Voice setup check",
  parameters,
  globals: shortPhone,
} satisfies Meta;

let bench: VoiceBench;

type Play = NonNullable<StoryObj["play"]>;
type Canvas = Parameters<Play>[0]["canvas"];

interface PageProps {
  dark?: boolean;
  set?: SetBench;
  path?: string;
}

const Page = ({ path = "/?view=voice&chat=7&panel=check", ...props }: PageProps) => (
  <VoiceExample {...props} path={path} connection={{ exposed: true }} made={made => {
    made.renewAfterMs = 1_000_000;
    bench = made;
  }} />
);
const story = (play: Play, props?: PageProps): StoryObj => ({ render: () => <Page {...props} />, play });

const tap = async (canvas: Canvas, name: string) => {
  const button = await canvas.findByRole("button", { name });
  await waitFor(() => { if (button.matches(":disabled")) throw new Error(`${name} is disabled`); });
  button.click();
};

// All of a step is in view on a short phone, and each button fits a finger.
async function fits(canvas: Canvas) {
  await expect(document.documentElement.scrollHeight).toBeLessThanOrEqual(window.innerHeight);
  await expect(document.documentElement.scrollWidth).toBeLessThanOrEqual(window.innerWidth);
  const check = canvas.getByRole("heading", { level: 2 }).closest<HTMLElement>(".setup-check")!;
  await expect(check.getBoundingClientRect().bottom).toBeLessThanOrEqual(window.innerHeight);
  const section = check.querySelector("section")!;
  await expect(section.scrollHeight).toBeLessThanOrEqual(section.clientHeight);
  for (const button of check.querySelectorAll("button")) {
    const { width, height } = button.getBoundingClientRect();
    await expect(Math.min(width, height)).toBeGreaterThanOrEqual(44); // oxlint-disable-line no-await-in-loop -- each in turn
  }
}

async function begun(canvas: Canvas) {
  await canvas.findByRole("heading", { name: "Listen" });
  await waitFor(() => { if (!bench.transport.streams.length) throw new Error("not yet"); });
  await bench.connect();
}

// The step of that name, reached by leaving out the others.
async function at(canvas: Canvas, title: string) {
  await begun(canvas);
  while (canvas.getByRole("heading", { level: 2 }).textContent !== title) {
    const before = canvas.getByRole("heading", { level: 2 }).textContent;
    canvas.getByRole("button", { name: "Skip this step" }).click();
    await waitFor(() => { if (canvas.getByRole("heading", { level: 2 }).textContent === before) throw new Error("not yet"); }); // oxlint-disable-line no-await-in-loop -- one step after another
  }
  await tap(canvas, "Start the microphone");
  await bench.connect();
  for (let i = 0; i < 6; i++) bench.hear();
}

const listen: Play = async ({ canvas }) => {
  await begun(canvas);
  await fits(canvas);
  await tap(canvas, "Play");
  await canvas.findByText("The reply is on its way…");
  await bench.playsOut();
  await canvas.findByText("How did it sound?");
  await fits(canvas);
};
export const Listen = story(listen);
export const DarkListen = story(listen, { dark: true });

export const SilentReply = story(async ({ canvas }) => {
  await begun(canvas);
  await tap(canvas, "Play");
  await bench.playsOut({ silent: true });
  await canvas.findByText(/No sound has come/);
  await expect(canvas.queryByRole("button", { name: "Smooth" })).toBeNull();
  await fits(canvas);
  await tap(canvas, "Next");
  while (!canvas.queryByRole("button", { name: "Check again" })) {
    canvas.getByRole("button", { name: "Skip this step" }).click();
    await new Promise(requestAnimationFrame); // oxlint-disable-line no-await-in-loop -- one step after another
  }
  await expect(canvas.getByRole("heading", { name: "One thing to improve" })).toHaveFocus();
  await expect(canvas.getByText(/A reply stayed silent/)).toBeVisible();
});

const talk = (title: string, words: string, levelDb: number, label: string): Play => async ({ canvas }) => {
  await at(canvas, title);
  await expect(await canvas.findByRole("meter", { name: "Microphone level" })).toBeVisible();
  await fits(canvas);
  await bench.utters("The review found two problems.", [], -20);
  await canvas.findByText(/“The review found two problems.”/);
  await expect(canvas.getByRole("button", { name: "Next" })).toBeDisabled();
  await bench.playsOut();
  await expect(canvas.getByRole("button", { name: "Next" })).toBeEnabled();
  await bench.utters(words, [], levelDb);
  await expect((await canvas.findByText(new RegExp(`“${words}”`))).textContent).toContain(label);
  await fits(canvas);
  await expect(canvas.getByRole("button", { name: "Next" })).toBeVisible();
};
export const TalkAsUsual = story(talk("Talk as usual", "And I have fixed them both.", -21, "Sent:"));
export const TalkSoftly = story(talk("Talk softly", "Leave the kitchen quote as it is.", -41, "Kept back, not sent:"));
export const FromFurtherAway = story(talk("From further away", "Ask the plumber for a new price.", -26, "Sent:"));
export const DarkTalkSoftly = story(talk("Talk softly", "Leave the kitchen quote as it is.", -41, "Kept back, not sent:"), { dark: true });

export const NoMicrophone = story(async ({ canvas }) => {
  bench.microphoneFails = "denied";
  await begun(canvas);
  canvas.getByRole("button", { name: "Skip this step" }).click();
  await tap(canvas, "Start the microphone");
  await bench.connect();
  await canvas.findByText(/microphone.*blocked|blocked.*microphone|Allow/i);
  await fits(canvas);
});

const counting = (title: string): Play => async ({ canvas }) => {
  await at(canvas, title);
  await fits(canvas);
  await tap(canvas, "Begin");
  await canvas.findByText(/^Say nothing: \d+ s$/);
  await expect(canvas.getByRole("button", { name: "Begin" })).toBeDisabled();
  await bench.utters("And now the weather for the weekend.", [], -30);
  await canvas.findByText(/And now the weather/);
  await fits(canvas);
};
export const SayNothing = story(counting("Say nothing"));
export const OtherPeopleTalking = story(counting("Other people talking"));

const interrupt: Play = async ({ canvas }) => {
  await at(canvas, "Interrupt a reply");
  await tap(canvas, "Play");
  await bench.playsOut();
  await canvas.findByText(/It went on to the end/);
  await fits(canvas);
  await tap(canvas, "Play again");
  const playback = await bench.plays();
  await canvas.findByText("Now say “Stop”.");
  await bench.starts(playback);
  await bench.ends();
  await bench.written("Stop.", [], -18);
  await canvas.findByText("“Stop” worked.");
  await fits(canvas);
};
export const InterruptAReply = story(interrupt);
export const DarkInterruptAReply = story(interrupt, { dark: true });

export const SwitchChats = story(async ({ canvas }) => {
  await at(canvas, "Switch chats");
  await bench.utters("Switch to the garden chat.", [], -20);
  await canvas.findByText("You are in Garden now.");
  await expect(canvas.getByText("It said: “Now in Garden.”")).toBeVisible();
  await expect(bench.chat.opened).toEqual([]);
  await fits(canvas);
  // The other steps were left out.
  await tap(canvas, "See the result");
  await expect(await canvas.findByRole("heading", { name: "What you checked works" })).toBeVisible();
});

// Too quiet for "stop" to be heard over a reply.
const result: Play = async ({ canvas }) => {
  await at(canvas, "Talk as usual");
  await bench.utters("The review found two problems, and I have fixed them both.", [], -37);
  await canvas.findByText(/^Sent:/);
  await bench.playsOut();
  await tap(canvas, "Next");
  while (!canvas.queryByRole("heading", { name: "Interrupt a reply" })) {
    canvas.getByRole("button", { name: "Skip this step" }).click();
    await new Promise(requestAnimationFrame); // oxlint-disable-line no-await-in-loop -- one step after another
  }
  await tap(canvas, "Play");
  await bench.playsOut();
  await tap(canvas, "It doesn’t stop");
  await tap(canvas, "It didn’t switch");
  await expect(await canvas.findByRole("heading", { name: "3 things to improve" })).toBeVisible();
  await expect(canvas.getByText(/Your microphone is quiet/)).toBeVisible();
  await expect(document.documentElement.scrollWidth).toBeLessThanOrEqual(window.innerWidth);
  await expect(bench.settings.of("7")).toEqual({});
  await tap(canvas, "Set “Interrupting a reply by talking” to “High: for a quiet voice”");
  await canvas.findByText(/Set for this conversation/);
  await expect(bench.settings.of("7")).toEqual({ sensitivity: "high" });
};
export const Result = story(result);
export const DarkResult = story(result, { dark: true });
export const DesktopResult: StoryObj = { ...story(result), globals: {} };

export const NotAllowedYet = story(async ({ canvas }) => {
  await canvas.findByRole("heading", { name: "Listen" });
  await canvas.findByText(/a service that you haven’t allowed yet/);
  await expect(canvas.getByRole("button", { name: "Play" })).toBeDisabled();
}, { set: b => {
  b.choices = offered();
  b.settings.change("7", { synthesis: "cloud-voice" });
} });

export const FromTheSettings: StoryObj = { ...story(async ({ canvas }) => {
  (await canvas.findByRole("link", { name: "Check my setup" })).click();
  await begun(canvas);
  canvas.getByRole("link", { name: "Back to talking" }).click();
  await expect(await canvas.findByRole("button", { name: "Hold to talk" })).toBeVisible();
}, { path: "/?view=voice&chat=7&panel=settings" }), globals: phone };

export const BeforeAnyConversation = story(async ({ canvas }) => {
  (await canvas.findByRole("link", { name: "Check my setup" })).click();
  await begun(canvas);
}, { path: "/?view=voice", set: b => { b.chat.recent = []; } });
