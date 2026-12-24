import { Code, ConnectError } from "@connectrpc/connect";
import { JobKind, JobState, ModelResult, type Destination, type JobFailure, type ModelOutcome, type ProfileRef, type ProviderProblem } from "@slop-factory/voice/admin";
import { going, sent, serviceKinds } from "../voice/service_words";

// Console's words for the codes that Slop Voice answers with. One that this
// page is too old to know is shown as it came.

const kinds: Record<string, string> = { ...serviceKinds, speech_detection: "Noticing speech", turn_detection: "Noticing the end of a turn" };
export const kindName = (kind: string) => kinds[kind] ?? kind;
export const profileName = ({ kind, name }: ProfileRef) => `${name} (${kindName(kind)})`;

const reasons: Record<string, string> = {
  unreachable: "nothing answers at its address",
  timeout: "it didn’t answer in time",
  unauthorised: "the provider refused the key",
  credential_unavailable: "the key’s file is missing, blank, or readable by others",
  model_not_found: "the provider doesn’t have the model",
  engine_not_installed: "the program that runs the model isn’t installed",
  engine_failed: "the program that runs the model failed",
  model_not_installed: "the model isn’t installed",
  model_damaged: "the model’s files are damaged",
  device_unavailable: "its graphics card isn’t available",
  destination_refused: "a local address led to another machine",
  rejected: "the provider answered with an error",
  bad_response: "the provider didn’t answer as expected",
  harness_unavailable: "pi isn’t installed, or doesn’t start",
  not_tool_free: "this version of pi can’t be held to text alone",
  unconfigured: "no profile is selected",
  internal: "a fault in Slop Voice: its log says more",
};
export const reasonWords = (reason: string) => reasons[reason] ?? (reason || "no reason was given");

export function providerProblem({ reason, model, httpStatus }: ProviderProblem) {
  const said = reasonWords(reason) + (httpStatus ? ` (HTTP ${httpStatus})` : "");
  if (reason === "model_not_installed" || reason === "model_damaged") return `${said}. Install ${model} under Models.`;
  return reason === "device_unavailable" ? `${said}. See Graphics cards.` : `${said}.`;
}

const failures: Record<string, string> = {
  unknown_model: "Slop Voice doesn’t know this model",
  external_model: "a server behind an endpoint looks after it",
  selected: "the configuration uses it",
  in_use: "the running service has it loaded. Reload the configuration first",
  busy: "something else is installing or removing it",
  not_installed: "it isn’t installed",
  damaged: "its files are damaged. Install it again",
  download_failed: "the download failed",
  cancelled: "cancelled",
  internal: "a fault in Slop Voice: its log says more",
};

const results: Partial<Record<ModelResult, string>> = {
  [ModelResult.INSTALLED]: "installed",
  [ModelResult.ALREADY_INSTALLED]: "already installed, and its files are intact",
  [ModelResult.UPDATED]: "updated. The service uses it after a reload",
  [ModelResult.UP_TO_DATE]: "up to date",
  [ModelResult.UNCATALOGUED]: "no longer in the catalogue, so there is nothing newer",
  [ModelResult.INTACT]: "intact",
  [ModelResult.REMOVED]: "removed",
};

export function outcomeWords({ result, failure, selectedBy, oldVersionLeft }: ModelOutcome) {
  if (result === ModelResult.FAILED) {
    const why = failures[failure] ?? `failed (${failure})`;
    return selectedBy.length ? `${why}, for ${selectedBy.map(profileName).join(", ")}` : why;
  }
  const done = results[result] ?? "finished, with a result this page doesn’t know";
  return oldVersionLeft ? `${done}. The old version couldn’t be deleted: the next install or update tries again` : done;
}

const jobFailures: Record<string, string> = {
  configuration_invalid: "The configuration file is invalid.",
  providers_failed: "What it would have loaded doesn’t work.",
  loading: "Slop Voice is still starting. Try again when it is ready.",
  busy: "Another reload is in progress. Try again when it is done.",
  internal: "Slop Voice had a fault. Its log says more.",
};
export const jobFailure = ({ code }: JobFailure) => jobFailures[code] ?? `It failed (${code}).`;

const jobs: Partial<Record<JobKind, [doing: string, noun: string]>> = {
  [JobKind.RELOAD]: ["Reloading the configuration", "Reload"],
  [JobKind.INSTALL]: ["Installing", "Install"],
  [JobKind.VERIFY]: ["Verifying", "Verification"],
  [JobKind.UPDATE]: ["Updating", "Update"],
  [JobKind.REMOVE]: ["Removing", "Removal"],
};
const states: Partial<Record<JobState, string>> = {
  [JobState.SUCCEEDED]: "done", [JobState.FAILED]: "failed", [JobState.CANCELLED]: "cancelled",
};

export function jobTitle({ kind, state, names }: { kind: JobKind; state: JobState; names: string[] }) {
  const [doing, noun] = jobs[kind] ?? ["Working", "Job"];
  const what = kind === JobKind.RELOAD ? "" : " " + (names.join(", ") || "every installed model");
  if (state === JobState.RUNNING) return `${doing}${what}…`;
  return `${noun}${what && " of" + what}: ${states[state] ?? "state unknown"}`;
}

// What went wrong with a call. away and the refusals of a key are handled
// before anyone reads this.
export function callProblem(error: unknown) {
  switch (ConnectError.from(error).code) {
    case Code.ResourceExhausted: return "Slop Voice has too many jobs running. Wait for one to finish.";
    case Code.InvalidArgument: return "Slop Voice didn’t understand the request, which is a fault in Console.";
    case Code.Internal: return "Slop Voice had a fault. Its log says more.";
    case Code.Unimplemented: return "This Slop Voice is too old to do that.";
    default: return "Slop Voice didn’t answer, so it isn’t known whether it got this.";
  }
}

const loopback = /^(localhost|127(\.\d+){3}|\[::1\])(:\d+)?$/;

export function destinationWords(kind: string, { offHost, host }: Destination) {
  if (!host) return offHost ? "Data leaves this machine" : "Runs in Slop Voice. Nothing leaves its machine";
  if (!offHost) return `Stays on Slop Voice’s machine, at ${host}`;
  const what = (sent as Partial<Record<string, string>>)[kind] ?? "What your microphone records goes";
  return `${what} ${going({ host, relayed: loopback.test(host) })}`;
}

const scale = (n: number, digits: number) => n.toLocaleString("en", { minimumFractionDigits: digits, maximumFractionDigits: digits });

// Sizes as `slop-voice model list` and `model devices` have them.
export function size(bytes: bigint) {
  const n = Number(bytes);
  if (n < 1e6) return `${Math.ceil(n / 1000)} kB`;
  return n < 1e9 ? `${Math.floor(n / 1e6)} MB` : `${scale(n / 1e9, 1)} GB`;
}
export const memory = (bytes: bigint) => `${scale(Number(bytes) / 2 ** 30, 1)} GiB`;
