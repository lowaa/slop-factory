import type { Meta, StoryObj } from "@storybook/react-vite";
import { expect, waitFor, within } from "storybook/test";
import { changing, cloudSummary, offered } from "../test/voice_choices";
import { reply, said, type VoiceBench } from "../test/voice";
import { VoiceExample, type VoiceExampleProps } from "../test/voice_example";
import { parameters, phone, type SetBench } from "../test/voice_setup";

export default {
  title: "Workspace/Voice settings",
  parameters,
} satisfies Meta;

let bench: VoiceBench;

const Page = (props: VoiceExampleProps) => <VoiceExample {...props} made={made => { bench = made; }} />;
const settingsPath = "/?view=voice&chat=7&panel=settings";

type Play = NonNullable<StoryObj["play"]>;

// Each at phone and desktop width, light and dark.
function shown(set: SetBench, play: Play, path?: string) {
  const light = () => <Page set={set} path={path} />;
  const dark = () => <Page dark set={set} path={path} />;
  return {
    desktop: { render: light, play } satisfies StoryObj,
    dark: { render: dark, play } satisfies StoryObj,
    mobile: { render: light, play, globals: phone } satisfies StoryObj,
    mobileDark: { render: dark, play, globals: phone } satisfies StoryObj,
  };
}

async function open(canvas: Parameters<Play>[0]["canvas"], name: RegExp | string = "Hold to talk") {
  await canvas.findByRole("button", { name });
  bench.chat.give({ kind: "status", status: "live" });
  await bench.connect();
}

const everything: SetBench = b => {
  b.choices = offered();
  b.settings.change("7", { preset: "coach", quietHours: "22:00-07:00", names: ["Ana", "Tailscale"], pronunciations: { nginx: "engine x" }, synthesis: "cloud-voice" });
  b.settings.agree(["synthesis>cloud.example"]);
};

const settings = shown(everything, async ({ canvas, userEvent }) => {
  const style = await canvas.findByRole("combobox", { name: "Style" });
  await expect(style).toHaveValue("coach");
  await expect(canvas.getByRole("textbox", { name: /Names to listen for/ })).toHaveValue("Ana\nTailscale");
  await expect(canvas.getByLabelText("From")).toHaveValue("22:00");
  await expect(await canvas.findByRole("combobox", { name: "Speaks" })).toHaveValue("cloud-voice");
  await expect(canvas.getByRole("option", { name: "cloud-voice, cloud-voice-1, to cloud.example" })).toBeInTheDocument();
  await expect(canvas.getByText(/The words to be spoken go to cloud.example/)).toBeVisible();
  await expect(canvas.getByText("cloud-voice doesn’t use these.")).toBeVisible();
  await userEvent.selectOptions(style, "status_only");
  await expect(bench.settings.of("7").preset).toBe("status_only");
  await userEvent.selectOptions(canvas.getByRole("combobox", { name: "Voice" }), "verse");
  await expect(bench.settings.of("7").voices).toEqual({ "cloud-voice": "verse" });
  const signals = canvas.getByRole("checkbox", { name: "Say that it heard you and is working" });
  await expect(signals).toBeChecked();
  await userEvent.click(signals);
  await expect(bench.settings.of("7").signals).toBe(false);
  await expect(document.documentElement.scrollWidth).toBeLessThanOrEqual(window.innerWidth);
}, settingsPath);
export const Settings: StoryObj = settings.desktop;
export const DarkSettings: StoryObj = settings.dark;
export const MobileSettings: StoryObj = settings.mobile;
export const MobileDarkSettings: StoryObj = settings.mobileDark;

const twoWhispers: SetBench = b => {
  b.choices = offered(all => [
    ...changing("whisper", { model: "whisper-large-v3-turbo", inShort: "faster" })(all),
    { ...all[0], name: "whisper-full", model: "whisper-large-v3-q5", selected: false, inShort: "more accurate, slower" },
  ]);
};

const transcribers = shown(twoWhispers, async ({ canvas, userEvent }) => {
  const choice = await canvas.findByRole("combobox", { name: "Writes down what you say" });
  await expect(within(choice).getAllByRole("option").map(({ textContent }) => textContent)).toEqual([
    "whisper: faster (default)", "cloud-ears, cloud-ears-1, to cloud.example", "whisper-full: more accurate, slower",
  ]);
  await expect(choice).toHaveAccessibleDescription("Uses whisper-large-v3-turbo.");
  await userEvent.selectOptions(choice, "whisper-full");
  await expect(bench.settings.of("7").transcription).toBe("whisper-full");
  await expect(choice).toHaveAccessibleDescription("Uses whisper-large-v3-q5.");
  await userEvent.selectOptions(choice, "cloud-ears");
  await expect(choice).not.toHaveAccessibleDescription();
  await userEvent.selectOptions(choice, "whisper-full");
  await expect(document.documentElement.scrollWidth).toBeLessThanOrEqual(window.innerWidth);
}, settingsPath);
export const Transcribers: StoryObj = transcribers.desktop;
export const DarkTranscribers: StoryObj = transcribers.dark;
export const MobileTranscribers: StoryObj = transcribers.mobile;
export const MobileDarkTranscribers: StoryObj = transcribers.mobileDark;

export const Words: StoryObj = {
  render: () => <Page set={b => { b.choices = offered(); }} path={settingsPath} />,
  play: async ({ canvas, userEvent }) => {
    await userEvent.type(await canvas.findByRole("textbox", { name: /Names to listen for/ }), "Ana\nTailscale\nBo,");
    await expect(canvas.getByRole("alert")).toHaveTextContent("Not used: “Bo,”.");
    await userEvent.type(canvas.getByRole("textbox", { name: "Word" }), "nginx");
    await userEvent.type(canvas.getByRole("textbox", { name: "Sounds like" }), "engine 10");
    await userEvent.click(canvas.getByRole("button", { name: "Add" }));
    await expect(canvas.getByText(/plain English letters/)).toBeVisible();
    await expect(bench.settings.of("7")).toEqual({ names: ["Ana", "Tailscale"] });
    await userEvent.clear(canvas.getByRole("textbox", { name: "Sounds like" }));
    await userEvent.type(canvas.getByRole("textbox", { name: "Sounds like" }), "engine x");
    await userEvent.click(canvas.getByRole("button", { name: "Add" }));
    await expect(bench.settings.of("7")).toEqual({ names: ["Ana", "Tailscale"], pronunciations: { nginx: "engine x" } });
    await userEvent.click(canvas.getByRole("button", { name: "Remove nginx" }));
    await expect(bench.settings.of("7").pronunciations).toEqual({});
    await userEvent.click(canvas.getByRole("checkbox", { name: "Quiet hours" }));
    await expect(bench.settings.of("7").quietHours).toBe("22:00-07:00");
    await userEvent.click(canvas.getByRole("button", { name: "Back to the defaults" }));
    await expect(bench.settings.of("7")).toEqual({});
    await expect(canvas.getByRole("textbox", { name: /Names to listen for/ })).toHaveValue("");
  },
};

const cloudEars: SetBench = b => {
  b.choices = offered(cloudSummary);
  b.settings.change("7", { transcription: "cloud-ears", synthesis: "cloud-voice" });
};

const consent = shown(cloudEars, async ({ canvas }) => {
  const card = await canvas.findByRole("region", { name: "Let your words leave this machine?" });
  await expect(card).toHaveTextContent(/What your microphone records while you talk.* go to cloud.example/);
  await expect(card).toHaveTextContent(/The agent’s replies go.* to models.example/);
  await expect(canvas.queryByRole("button", { name: "Hold to talk" })).toBeNull();
  await expect(canvas.queryByRole("button", { name: "Keep replies on screen" })).toBeNull();
  await expect(canvas.getByRole("button", { name: "Allow" }).getBoundingClientRect().bottom).toBeLessThanOrEqual(window.innerHeight);
});
export const Consent: StoryObj = consent.desktop;
export const DarkConsent: StoryObj = consent.dark;
export const MobileConsent: StoryObj = consent.mobile;
export const MobileDarkConsent: StoryObj = consent.mobileDark;

export const Allowed: StoryObj = {
  ...consent.mobile,
  play: async ({ canvas, userEvent }) => {
    await userEvent.click(await canvas.findByRole("button", { name: "Allow" }));
    await expect(await canvas.findByRole("button", { name: "Hold to talk" })).toBeVisible();
    await expect(canvas.getByRole("link", { name: "Uses cloud.example, models.example" })).toBeVisible();
    await userEvent.click(canvas.getByRole("link", { name: /^Uses/ }));
    await userEvent.click(await canvas.findByRole("button", { name: "Stop allowing cloud-ears" }));
    await expect(bench.settings.consents()).toEqual(["synthesis>cloud.example", "summary>models.example"]);
  },
};

export const RepliesOnScreen: StoryObj = {
  render: () => <Page set={b => { b.choices = offered(cloudSummary); }} />,
  play: async ({ canvas, userEvent }) => {
    await userEvent.click(await canvas.findByRole("button", { name: "Keep replies on screen" }));
    await expect(await canvas.findByRole("button", { name: "Hold to talk" })).toBeVisible();
    await expect(canvas.queryByRole("button", { name: "Allow" })).toBeNull();
    await expect(bench.settings.consents()).toEqual([]);
  },
};

const trouble = shown(b => {
  b.choices = offered(changing("cloud-ears", { state: "failed" }));
  b.settings.change("7", { transcription: "cloud-ears", synthesis: "studio" });
  b.settings.agree(["transcription>cloud.example"]);
}, async ({ canvas }) => {
  await expect(await canvas.findByText(/cloud-ears, which you chose to write down what you say, isn’t working right now/)).toBeVisible();
  await expect(canvas.getByText(/studio, which you chose to speak, isn’t offered by Slop Voice any more. Replies stay on screen/)).toBeVisible();
  await expect(canvas.queryByRole("button", { name: "Hold to talk" })).toBeNull();
  await expect(canvas.getByRole("link", { name: "Choose another" })).toBeVisible();
});
export const Trouble: StoryObj = trouble.desktop;
export const MobileDarkTrouble: StoryObj = trouble.mobileDark;

const quiet = shown(b => {
  b.choices = offered();
  b.now = new Date(2026, 0, 1, 23);
  b.settings.change("7", { quietHours: "22:00-07:00" });
}, async ({ canvas, userEvent }) => {
  await open(canvas);
  await bench.say("Go on.");
  bench.chat.update({}, [said("10", "Go on."), reply("11", "10", "Warning: the disk is nearly full.")]);
  await expect(await canvas.findByText(/nothing is spoken until 07:00/)).toBeVisible();
  await expect(bench.spoken).toEqual([]);
  await userEvent.click((await canvas.findAllByRole("button", { name: "Read aloud" })).at(-1)!);
  await expect(bench.spoken).toEqual(["Warning: the disk is nearly full."]);
  await expect(await canvas.findByRole("button", { name: "More detail aloud" })).toBeVisible();
  await userEvent.click(canvas.getByRole("button", { name: "Speak anyway" }));
  await waitFor(() => expect(canvas.queryByText(/nothing is spoken/)).toBeNull());
});
export const QuietHours: StoryObj = quiet.desktop;
export const MobileQuietHours: StoryObj = quiet.mobile;
export const MobileDarkQuietHours: StoryObj = quiet.mobileDark;
