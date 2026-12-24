import type { Meta, StoryObj } from "@storybook/react-vite";
import { Code } from "@connectrpc/connect";
import { JobKind, JobState, ModelResult, ModelState, ProfileChange } from "@slop-factory/voice/admin";
import { useState } from "react";
import { expect, waitFor, within } from "storybook/test";
import { Example } from "../test/example";
import { snapshot } from "../test/fixtures";
import { adminKey, configuration, job, models, proposed, refuse, ServiceBench, type BenchOptions } from "../test/voice_service";
import { parameters, phone } from "../test/voice_setup";

export default { title: "Workspace/Slop Voice", parameters } satisfies Meta;

// Each story's own, made as it is shown and used by its play function.
let bench: ServiceBench;

type SetBench = (b: ServiceBench) => void;
type Play = NonNullable<StoryObj["play"]>;
type Context = Parameters<Play>[0];

function Page({ set, dark, options }: { set?: SetBench; dark?: boolean; options?: BenchOptions }) {
  const [{ admin }] = useState(() => {
    bench = new ServiceBench(options);
    set?.(bench);
    return bench;
  });
  return <Example dark={dark} path="/?view=settings&panel=voice" initial={{ state: "connected", snapshot }} admin={admin} />;
}

async function unlock({ canvas, userEvent }: Context, key = adminKey) {
  await userEvent.type(await canvas.findByLabelText("Admin key"), key);
  await userEvent.click(canvas.getByRole("button", { name: "Open" }));
}

const region = async ({ canvas }: Context, name: string) => within(await canvas.findByRole("region", { name }));
const story = (play: Play, set?: SetBench, options?: BenchOptions): StoryObj => ({ render: () => <Page set={set} options={options} />, play });
const opened = (play: Play, set?: SetBench, options?: BenchOptions) => story(async context => { await unlock(context); await play(context); }, set, options);
// So that only the end of a job has the page read anything again.
const never = { rest: 3_600_000 };

const overview: Play = async context => {
  const { canvas } = context;
  const health = await region(context, "Health");
  await expect(await health.findByText("Voice can be used.")).toBeVisible();
  await expect(health.getByText("Not working: the provider refused the key")).toBeVisible();
  const settings = await region(context, "Configuration");
  await expect(await settings.findByText("speech-1 · Offered to conversations")).toBeVisible();
  await expect(settings.getByText("22:00-07:00")).toBeVisible();
  const cards = await region(context, "Graphics cards");
  await expect(await cards.findByText(/4\.0 GiB of 15\.9 GiB in use/)).toBeVisible();
  await expect(cards.getByText(/whisper \(Writing down\)/)).toBeVisible();
  await expect(canvas.getByRole("heading", { level: 1, name: "Slop Voice" })).toBeVisible();
};
export const Overview = opened(overview);
export const OverviewMobile: StoryObj = { ...Overview, globals: phone };
export const OverviewDark: StoryObj = { ...Overview, render: () => <Page dark /> };
export const OverviewMobileDark: StoryObj = { ...Overview, globals: phone, render: () => <Page dark /> };

export const ProfileDetails = opened(async context => {
  const { userEvent } = context;
  const settings = await region(context, "Configuration");
  await userEvent.click(await settings.findByText("studio"));
  await expect(settings.getByText("The words to be spoken go to speech.example.test.")).toBeVisible();
  await expect(settings.getByText("Set on the server")).toBeVisible();
});

export const WrongKey = story(async context => {
  const { canvas } = context;
  await unlock(context, "not-the-key");
  await expect(await canvas.findByRole("alert")).toHaveTextContent("Slop Voice didn’t take that key.");
  await expect(canvas.queryByRole("region", { name: "Health" })).toBeNull();
});

export const KeyWithoutAnAnswer = story(async context => {
  const { canvas } = context;
  await canvas.findByLabelText("Admin key");
  bench.gate = () => Code.Unavailable;
  await unlock(context);
  await expect(await canvas.findByRole("alert")).toHaveTextContent("Slop Voice didn’t answer. Try again.");
});

export const KeyForgotten = opened(async context => {
  const { canvas, userEvent } = context;
  await userEvent.click(await canvas.findByRole("button", { name: "Forget the key" }));
  await expect(await canvas.findByLabelText("Admin key")).toHaveValue("");
  await expect(canvas.queryByText("Voice can be used.")).toBeNull();
});

export const KeyNoLongerRight = opened(async context => {
  await region(context, "Health");
  bench.gate = () => Code.Unauthenticated;
  await expect(await context.canvas.findByLabelText("Admin key")).toBeVisible();
});

const unavailable = (text: RegExp, set: SetBench) => story(async ({ canvas }) => {
  await expect(await canvas.findByText(text)).toBeVisible();
  await expect(canvas.queryByLabelText("Admin key")).toBeNull();
}, set);
export const Off = unavailable(/make an admin key on the machine/, b => { b.gate = () => Code.Unimplemented; });
export const Insecure = unavailable(/Open Console at its HTTPS address/, b => { b.gate = () => Code.PermissionDenied; });
export const Old = unavailable(/It is from before Console could do that/, b => { b.gate = () => Code.Unknown; });

export const PlainHTTP: StoryObj = {
  render: () => <Page options={{ secure: false }} />,
  play: async ({ canvas }) => {
    await expect(await canvas.findByText(/Open Console at its HTTPS address/)).toBeVisible();
    await expect(bench.calls).toHaveLength(0);
  },
};

export const UnreachableThenBack = story(async ({ canvas }) => {
  await expect(await canvas.findByText(/This page keeps trying/)).toBeVisible();
  bench.gate = () => Code.Unauthenticated;
  await expect(await canvas.findByLabelText("Admin key")).toBeVisible();
}, b => { b.voiceAnswers = false; b.gate = () => Code.Unavailable; });

export const NotSetUp: StoryObj = {
  render: () => <Example path="/?view=settings&panel=voice" initial={{ state: "connected", snapshot }} />,
  play: async ({ canvas }) => { await expect(await canvas.findByText(/there is no Slop Voice to look after/)).toBeVisible(); },
};

export const OldAfterLosingTheConnection = opened(async context => {
  const health = await region(context, "Health");
  await health.findByText("Voice can be used.");
  bench.gate = () => Code.Unavailable;
  await expect(await health.findByRole("alert")).toHaveTextContent("What is below may be old.");
  await expect(health.getByText("Voice can be used.")).toBeVisible();
  bench.gate = () => undefined;
  await waitFor(() => expect(health.queryByRole("alert")).toBeNull());
});

export const OlderServiceHidesOnlyWhatItLacks = opened(async context => {
  await region(context, "Models");
  await waitFor(() => expect(context.canvas.queryByRole("region", { name: "Graphics cards" })).toBeNull());
}, b => { b.answers.getHardware = refuse(Code.Unimplemented); });

async function reload(context: Context) {
  const settings = await region(context, "Configuration");
  await context.userEvent.click(await settings.findByRole("button", { name: "Check the file" }));
  await expect(await settings.findByText("Speaking: kokoro → studio")).toBeVisible();
  await expect(settings.getByText("Speaking, studio: The words to be spoken go to speech.example.test.")).toBeVisible();
  await expect(settings.getByText(/slop-voice service restart/).closest("p")).toHaveTextContent("listen");
  await expect(bench.asked("ReloadConfiguration")).toHaveLength(0);
  await context.userEvent.click(settings.getByRole("button", { name: "Reload" }));
  return region(context, "Jobs");
}

export const Reload = opened(async context => {
  const jobs = await reload(context);
  await expect(await jobs.findByText("Reloading the configuration…")).toBeVisible();
  bench.jobs = [job(JobKind.RELOAD, JobState.SUCCEEDED, { reload: { profiles: [
    { kind: "transcription", change: ProfileChange.KEPT, profile: "whisper" }, { kind: "synthesis", change: ProfileChange.LOADED, profile: "studio" }, { kind: "turn_detection", change: ProfileChange.OFF },
  ] } })];
  bench.answers.getConfiguration = () => ({ configuration: proposed });
  await expect(await jobs.findByText("Reload: done")).toBeVisible();
  await expect(jobs.getByText("now studio")).toBeVisible();
  const speaking = await region(context, "Speaking");
  await waitFor(() => expect(speaking.getByText("studio").closest("summary")).toHaveTextContent("In use"));
}, b => { b.answers.reloadConfiguration = () => { b.jobs = [job(JobKind.RELOAD, JobState.RUNNING)]; return { job: b.jobs[0] }; }; }, never);

export const ReloadFails = opened(async context => {
  const jobs = await reload(context);
  const alert = await jobs.findByRole("alert");
  await expect(alert).toHaveTextContent("What it would have loaded doesn’t work.");
  await expect(alert).toHaveTextContent("studio (Speaking): the provider refused the key (HTTP 401).");
}, b => {
  b.answers.reloadConfiguration = () => {
    b.jobs = [job(JobKind.RELOAD, JobState.FAILED, { failure: { code: "providers_failed", providers: [{ profile: { kind: "synthesis", name: "studio" }, reason: "unauthorised", httpStatus: 401 }] } })];
    return { job: b.jobs[0] };
  };
});

export const InvalidFile = opened(async context => {
  const settings = await region(context, "Configuration");
  await expect(await (await region(context, "Models")).findByRole("alert")).toHaveTextContent("the models can’t be told");
  await expect(await settings.findByText("synthesis.kokoro.voices")).toBeVisible();
  await expect(settings.getByRole("alert")).toHaveTextContent("line 12");
  await expect(settings.queryByRole("button", { name: "Reload" })).toBeNull();
  // Put right on the machine, which the page notices by itself.
  bench.answers.listModels = () => models;
  bench.answers.checkConfiguration = () => ({ configuration: proposed });
  await expect(await settings.findByText("The file is valid")).toBeVisible();
}, b => {
  b.answers.listModels = refuse(Code.FailedPrecondition);
  b.answers.checkConfiguration = () => ({ problems: [{ setting: "synthesis.kokoro.voices", line: 12 }] });
});

// The page doesn't wait until it next asks for the models.
export const FileFoundInvalid = opened(async context => {
  const settings = await region(context, "Configuration");
  const listed = await region(context, "Models");
  await listed.findByRole("button", { name: "Verify kokoro" });
  bench.answers.listModels = refuse(Code.FailedPrecondition);
  bench.answers.checkConfiguration = () => ({ problems: [{ setting: "listen" }] });
  await context.userEvent.click(await settings.findByRole("button", { name: "Check the file" }));
  await expect(await listed.findByRole("alert")).toHaveTextContent("the models can’t be told");
}, undefined, never);

export const ModelStateFromANewerService = opened(async ({ canvas }) => {
  await expect(await canvas.findByText("State unknown")).toBeVisible();
  await expect(canvas.queryByRole("button", { name: / later$/ })).toBeNull();
}, b => { b.answers.listModels = () => ({ models: [{ name: "later", state: 99 as ModelState }] }); });

export const Install = opened(async context => {
  const { canvas, userEvent } = context;
  await userEvent.click(await canvas.findByRole("button", { name: "Install whisper-small" }));
  const jobs = await region(context, "Jobs");
  await expect(await jobs.findByText(/95 MB of 190 MB/)).toBeVisible();
  await expect(canvas.getByRole("button", { name: "Install listen-cpu" })).toBeDisabled();
  await expect(canvas.getByRole("button", { name: "Verify all installed" })).toBeDisabled();
  await expect(canvas.getByRole("button", { name: "Verify kokoro" })).toBeEnabled();
  await userEvent.click(jobs.getByRole("button", { name: "Cancel" }));
  bench.jobs = [job(JobKind.INSTALL, JobState.CANCELLED, { names: ["whisper-small"], outcomes: [{ model: "whisper-small", result: ModelResult.FAILED, failure: "cancelled" }] })];
  await expect(await jobs.findByText("Install of whisper-small: cancelled")).toBeVisible();
  await expect(jobs.queryByRole("alert")).toBeNull();
  await expect(bench.asked("CancelJob")).toHaveLength(1);
}, b => {
  b.answers.installModels = ({ names }) => {
    b.jobs = [job(JobKind.INSTALL, JobState.RUNNING, { names, download: { model: "whisper-small", receivedBytes: 95_000_000n, totalBytes: 190_000_000n } })];
    return { job: b.jobs[0] };
  };
});

// The answer to the first request is lost, so the page asks again.
export const LostAnswer = opened(async context => {
  await context.userEvent.click(await context.canvas.findByRole("button", { name: "Verify kokoro" }));
  const jobs = await region(context, "Jobs");
  await expect(await jobs.findByText("Verification of kokoro: failed")).toBeVisible();
  const ids = bench.asked("VerifyModels").map(({ request }) => (request as { requestId: string }).requestId);
  await expect(ids).toHaveLength(2);
  await expect(ids[0]).toBe(ids[1]);
  await expect(await context.canvas.findByRole("button", { name: "Install again kokoro" })).toBeEnabled();
}, b => {
  b.answers.verifyModels = () => {
    if (!b.jobs.length) {
      b.jobs = [job(JobKind.VERIFY, JobState.FAILED, { names: ["kokoro"], outcomes: [{ model: "kokoro", result: ModelResult.FAILED, failure: "damaged" }] })];
      return refuse(Code.Unavailable)();
    }
    return { job: b.jobs[0] };
  };
});

export const RemoveAsksFirst = opened(async context => {
  const { canvas, userEvent } = context;
  await expect(await canvas.findByText("Used by kokoro (Speaking)")).toBeVisible();
  await expect(canvas.queryByRole("button", { name: "Remove kokoro" })).toBeNull();
  await userEvent.click(canvas.getByRole("button", { name: "Remove smart-turn" }));
  await expect(bench.asked("RemoveModels")).toHaveLength(0);
  await userEvent.click(canvas.getByRole("button", { name: "Delete" }));
  const jobs = await region(context, "Jobs");
  await expect(await jobs.findByRole("alert")).toHaveTextContent("Slop Voice has too many jobs running.");
  await expect(jobs.queryByRole("button", { name: "Try again" })).toBeNull();
}, b => { b.answers.removeModels = refuse(Code.ResourceExhausted); });

export const JobForgotten = opened(async context => {
  await region(context, "Jobs");
  bench.answers.getJob = refuse(Code.NotFound);
  bench.jobs = [];
  await waitFor(() => expect(context.canvas.queryByRole("region", { name: "Jobs" })).toBeNull());
}, b => { b.jobs = [job(JobKind.UPDATE, JobState.RUNNING)]; }, never);

export const NothingThere = opened(async context => {
  await expect(await context.canvas.findByText("There are none. Models run on the CPU.")).toBeVisible();
  await expect(context.canvas.queryByRole("button", { name: "Update all installed" })).toBeNull();
}, b => {
  b.answers.getHardware = () => ({});
  b.answers.listModels = () => ({});
  b.answers.getConfiguration = () => ({ configuration: { ...configuration, defaults: undefined } });
});
