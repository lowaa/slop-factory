import type { Meta, StoryObj } from "@storybook/react-vite";
import { MemoryStore } from "@slop-factory/storage";
import { StreamError, type Readiness } from "@slop-factory/voice";
import { expect, waitFor, within } from "storybook/test";
import { Example } from "../test/example";
import { snapshot } from "../test/fixtures";
import { idle, reply, said, type VoiceBench } from "../test/voice";
import { VoiceExample, type VoiceExampleProps } from "../test/voice_example";
import { conversation, nearLongRoad, others, parameters, phone, shortPhone, type SetBench } from "../test/voice_setup";
import { VoiceChatError } from "./voice_chat";

export default {
  title: "Workspace/Voice",
  parameters,
} satisfies Meta;

// Each story's own, made as it is shown and played by its play function.
let bench: VoiceBench;

const Page = (props: VoiceExampleProps) => <VoiceExample {...props} made={made => { bench = made; }} />;

type Canvas = Parameters<NonNullable<StoryObj["play"]>>[0]["canvas"];

const talkButton = (canvas: Canvas) => canvas.findByRole("button", { name: "Hold to talk" });

async function connected(canvas: Canvas) {
  await talkButton(canvas);
  bench.chat.give({ kind: "status", status: "live" });
  await bench.connect();
}

const story = (play: StoryObj["play"], set?: SetBench): StoryObj => ({ render: () => <Page set={set} />, play });
const variants = (one: StoryObj, set?: SetBench) => ({
  mobile: { ...one, globals: phone } satisfies StoryObj,
  dark: { ...one, render: () => <Page dark set={set} /> } satisfies StoryObj,
  mobileDark: { ...one, globals: phone, render: () => <Page dark set={set} /> } satisfies StoryObj,
});

export const Resting: StoryObj = story(async ({ canvas }) => {
  await connected(canvas);
  await expect(canvas.getByRole("link", { name: "Voice" })).toHaveAttribute("aria-current", "page");
  await expect(await canvas.findByText("The microphone is off.")).toBeVisible();
  await expect(bench.microphones).toBe(0);
  await expect(canvas.getByRole("link", { name: "Full history in Conversations" })).toHaveAttribute("href", "/?view=chat&chat=7");
});

// Found by role in the phone's own layout, where navigation is a page.
const resting: StoryObj["play"] = async ({ canvas }) => {
  await connected(canvas);
  await expect(await canvas.findByText("The microphone is off.")).toBeVisible();
  await expect(canvas.getByRole("button", { name: "Hold to talk" }).getBoundingClientRect().bottom).toBeLessThanOrEqual(window.innerHeight);
};
export const MobileResting: StoryObj = { ...Resting, globals: phone, play: resting };
export const DarkResting: StoryObj = variants(Resting).dark;
export const MobileDarkResting: StoryObj = { ...DarkResting, globals: phone, play: resting };

export const ScrolledUp: StoryObj = story(async ({ canvas, userEvent }) => {
  await connected(canvas);
  const list = canvas.getByRole("region", { name: "Conversation" });
  list.scrollTop -= 200;
  await expect(await canvas.findByRole("button", { name: "Jump to latest" })).toBeVisible();
  bench.chat.update({}, [said("10", "Go on."), reply("11", "10", "Both findings are fixed.")]);
  const latest = await canvas.findByRole("button", { name: "Jump to latest (New messages)" });
  await userEvent.click(latest);
  await waitFor(() => expect(latest).not.toBeInTheDocument());
  await expect(list).toHaveFocus();
  list.scrollTop -= 200;
  await expect(await canvas.findByRole("button", { name: "Jump to latest" })).toBeVisible();
}, conversation);
export const MobileScrolledUp: StoryObj = variants(ScrolledUp, conversation).mobile;
export const DarkScrolledUp: StoryObj = variants(ScrolledUp, conversation).dark;
export const MobileDarkScrolledUp: StoryObj = variants(ScrolledUp, conversation).mobileDark;

const longTitle: SetBench = b => {
  b.chat.snapshots[7].chat = { ...idle, title: "Voice chat, 26 December at 10:42 am, about the release" };
};
const renaming: StoryObj["play"] = async ({ canvas, userEvent }) => {
  await connected(canvas);
  const pencil = canvas.getByRole("button", { name: "Rename conversation" });
  const { width, height, right } = pencil.getBoundingClientRect();
  await expect(Math.min(width, height)).toBeGreaterThanOrEqual(44);
  await expect(right).toBeLessThanOrEqual(window.innerWidth);
  await userEvent.click(pencil);
  const field = canvas.getByRole("textbox", { name: "Conversation title" });
  await expect(field).toHaveFocus();
  await userEvent.keyboard("{Escape}");
  await expect(canvas.getByRole("button", { name: "Rename conversation" })).toHaveFocus();
  await userEvent.keyboard("{Enter}");
  bench.chat.renamings = [() => Promise.reject(new VoiceChatError("unknown", "unreachable"))];
  await userEvent.keyboard("Mars{Enter}");
  await expect(await canvas.findByText(/^Couldn’t confirm the new name/)).toBeVisible();
  await expect(canvas.getByRole("textbox", { name: "Conversation title" })).toHaveValue("Mars");
};
export const Renaming: StoryObj = story(renaming, longTitle);
export const MobileRenaming: StoryObj = variants(Renaming, longTitle).mobile;
export const DarkRenaming: StoryObj = variants(Renaming, longTitle).dark;
export const MobileDarkRenaming: StoryObj = variants(Renaming, longTitle).mobileDark;

const renamed: StoryObj["play"] = async ({ canvas, userEvent }) => {
  await connected(canvas);
  await userEvent.click(canvas.getByRole("button", { name: "Rename conversation" }));
  await userEvent.keyboard("Mars");
  await userEvent.click(canvas.getByRole("button", { name: "Save" }));
  await expect(await canvas.findByRole("link", { name: "Mars. Change conversation" })).toBeVisible();
  await expect(canvas.getByText("This chat is now called Mars.")).toBeVisible();
  await expect(canvas.getByRole("button", { name: "Undo the new name" })).toBeVisible();
};
export const Renamed: StoryObj = story(renamed, longTitle);
export const MobileRenamed: StoryObj = variants(Renamed, longTitle).mobile;
export const MobileDarkRenamed: StoryObj = variants(Renamed, longTitle).mobileDark;

export const Listening: StoryObj = story(async ({ canvas, userEvent }) => {
  await connected(canvas);
  (await talkButton(canvas)).focus();
  await userEvent.keyboard("[Space>]");
  await expect(await canvas.findByText(/Starting the microphone/)).toBeVisible();
  await expect(canvas.queryByRole("meter")).toBeNull();
  await bench.settle();
  bench.hear();
  await expect(await canvas.findByText("Listening")).toBeVisible();
  await expect(canvas.getByRole("button", { name: "Let go to send" })).toBeVisible();
  const level = canvas.getByRole("meter", { name: "Microphone level" });
  await waitFor(() => expect(Number(level.getAttribute("aria-valuenow"))).toBeGreaterThan(50));
});
export const MobileListening: StoryObj = variants(Listening).mobile;
export const MobileDarkListening: StoryObj = variants(Listening).mobileDark;

export const WholeTurn: StoryObj = story(async ({ canvas, userEvent }) => {
  await connected(canvas);
  (await talkButton(canvas)).focus();
  await userEvent.keyboard("[Space>]");
  await bench.settle();
  bench.hear();
  await canvas.findByText("Listening");
  await userEvent.keyboard("[/Space]");
  await expect(await canvas.findByText("Writing down what you said…")).toBeVisible();
  await bench.written("Fix the last two.");
  bench.chat.update({ working: true, turn: "10" }, [said("10", "Fix the last two.")]);
  await expect(await canvas.findByText(/The agent is working/)).toBeVisible();
  bench.chat.update({}, [reply("11", "10", "Both are fixed. See [the ticket](ticket:7).")]);
  await expect(await canvas.findByText(/Reading the reply aloud/)).toBeVisible();
  await expect(canvas.getByText("How is the review going?")).toBeInTheDocument();
  await userEvent.click(canvas.getByRole("button", { name: "Stop speaking" }));
  await expect(await canvas.findByText("The microphone is off.")).toBeVisible();
});

export const Speaking: StoryObj = story(async ({ canvas }) => {
  await connected(canvas);
  await bench.say("Go on.");
  bench.chat.update({}, [said("10", "Go on."), reply("11", "10", "Both findings are fixed.")]);
  await expect(await canvas.findByRole("button", { name: "Stop speaking" })).toBeVisible();
});
export const MobileSpeaking: StoryObj = variants(Speaking).mobile;
export const MobileDarkSpeaking: StoryObj = variants(Speaking).mobileDark;

async function handsFree(canvas: Canvas) {
  await connected(canvas);
  const start = await canvas.findByRole("button", { name: "Start hands-free" });
  await waitFor(() => expect(start).toBeEnabled());
  start.click();
  await bench.connect();
  bench.hear();
  await expect(await canvas.findByText("Listening")).toBeVisible();
}

export const HandsFree: StoryObj = story(async ({ canvas, userEvent }) => {
  await handsFree(canvas);
  await bench.starts();
  await expect(await canvas.findByText("Hearing you")).toBeVisible();
  await bench.ends();
  await bench.written("Go on.");
  bench.chat.update({}, [said("10", "Go on."), reply("11", "10", "Both findings are fixed.")]);
  await expect(await canvas.findByText(/Talk to interrupt the reply/)).toBeVisible();
  await userEvent.click(canvas.getByRole("button", { name: "Mute" }));
  await expect(await canvas.findByText("Muted. Reading the reply aloud.")).toBeVisible();
  await expect(bench.microphones).toBe(0);
  await expect(canvas.queryByRole("meter")).toBeNull();
  await userEvent.click(canvas.getByRole("button", { name: "Unmute" }));
  await userEvent.click(canvas.getByRole("button", { name: "End hands-free" }));
  await expect(await talkButton(canvas)).toBeVisible();
  await expect(bench.microphones).toBe(0);
});

const interruptible: StoryObj["play"] = async ({ canvas, userEvent }) => {
  await handsFree(canvas);
  await bench.utters("Go on.");
  bench.chat.update({}, [said("10", "Go on."), reply("11", "10", "Both findings are fixed.")]);
  bench.chat.update({ working: true, turn: "12", queued: ["14"] }, [said("12", "And the tests?")]);
  await expect(await canvas.findByRole("button", { name: "Cancel turn and 1 waiting" })).toBeVisible();
  await userEvent.click(canvas.getByRole("link", { name: "Voice settings" }));
  await userEvent.selectOptions(await canvas.findByRole("combobox", { name: "Interrupting a reply by talking" }), "low");
  await expect(bench.stream.sent.findLast(({ kind }) => kind === "set_sensitivity")).toMatchObject({ sensitivity: "low" });
  await userEvent.click(canvas.getByRole("link", { name: "Back to talking" }));
  await canvas.findByRole("button", { name: "Mute" });
  await expect(canvas.queryByRole("combobox")).toBeNull();
  await expect(canvas.getByRole("button", { name: "End hands-free" }).getBoundingClientRect().bottom).toBeLessThanOrEqual(window.innerHeight);
};
export const Interruptible: StoryObj = story(interruptible);
export const MobileInterruptible: StoryObj = variants(Interruptible).mobile;
export const DarkInterruptible: StoryObj = variants(Interruptible).dark;
export const MobileDarkInterruptible: StoryObj = variants(Interruptible).mobileDark;

// Only an order to stop is heard while the question is read, and the microphone listens for the answer once
// it has been. It is off while the list is shown, which has no sign of it.
export const HandsFreeQuestion: StoryObj = story(async ({ canvas, userEvent }) => {
  await handsFree(canvas);
  await bench.utters("Merge ticket 7.", [{ words: "7", reason: "critical" }]);
  await expect(await canvas.findByRole("button", { name: "Send" })).toBeVisible();
  await expect(bench.microphones).toBe(1);
  const question = bench.sounds();
  await expect(await canvas.findByText("Asking. Only “stop” or “cancel” is heard until it has been read.")).toBeInTheDocument();
  await expect(canvas.getByText("“Stop” only")).toBeVisible();
  await expect(bench.isHeard()).toBe(true);
  await expect(canvas.getByText("Or answer aloud. Say “send”, “discard” or the right number.")).toBeVisible();
  await expect(canvas.queryByText(/hold the button/)).toBeNull();
  await bench.stream.receive({ kind: "playback_ended", playbackId: question, reason: "finished", failure: "" });
  await waitFor(() => expect(bench.isHeard()).toBe(true));
  await expect(await canvas.findByText("Listening for your answer")).toBeVisible();
  await userEvent.click(canvas.getByRole("button", { name: "Send" }));
  await waitFor(() => expect(bench.microphones).toBe(1));
  await userEvent.click(canvas.getByRole("link", { name: /Change conversation/ }));
  await waitFor(() => expect(bench.microphones).toBe(0));
  await userEvent.click(await canvas.findByRole("link", { name: "Back to talking" }));
  await waitFor(() => expect(bench.microphones).toBe(1));
});

export const QuestionStopped: StoryObj = story(async ({ canvas }) => {
  await handsFree(canvas);
  await bench.utters("Merge ticket 7.", [{ words: "7", reason: "critical" }]);
  await expect(await canvas.findByRole("button", { name: "Send" })).toBeVisible();
  await bench.starts(bench.sounds());
  await bench.ends();
  await bench.written("Cancel.");
  await expect(await canvas.findByText("Discarded. Nothing was sent.")).toBeVisible();
  await expect(canvas.queryByRole("button", { name: "Send" })).toBeNull();
});

export const QuestionUnheard: StoryObj = story(async ({ canvas }) => {
  await handsFree(canvas);
  bench.desk.personalise({ sensitivity: "off" });
  await bench.utters("Merge ticket 7.", [{ words: "7", reason: "critical" }]);
  bench.sounds();
  await expect(await canvas.findByText("Asking. Not listening until the question has been read.")).toBeInTheDocument();
  await expect(canvas.getByText("Asking, not listening")).toBeVisible();
  await expect(bench.isHeard()).toBe(false);
});

export const CancelTurn: StoryObj = story(async ({ canvas, userEvent }) => {
  await connected(canvas);
  await expect(canvas.queryByRole("button", { name: /Cancel turn/ })).toBeNull();
  bench.chat.update({ working: true, turn: "10" }, [said("10", "Fix the last two.")]);
  await userEvent.click(await canvas.findByRole("button", { name: "Cancel turn" }));
  await expect(bench.chat.cancelled).toEqual([{ chat: "7", turn: "10" }]);
  await expect(await canvas.findByText("The turn was cancelled.")).toBeVisible();
});

const doubtfulCancel: StoryObj["play"] = async ({ canvas }) => {
  await connected(canvas);
  bench.chat.update({ working: true, turn: "10" }, [said("10", "Fix the last two.")]);
  await bench.say("Cancel the turn.", [{ words: "Cancel", reason: "unclear" }]);
  await expect(await canvas.findByRole("heading", { name: "Cancel the agent’s turn?" })).toHaveFocus();
  await expect(bench.chat.cancelled).toEqual([]);
  await expect(canvas.getByRole("button", { name: "Yes, cancel it" })).toBeVisible();
  await expect(canvas.getByText(/Say “yes, cancel it” or “keep it going”/)).toBeVisible();
};
export const DoubtfulCancel: StoryObj = story(doubtfulCancel);
export const MobileDoubtfulCancel: StoryObj = variants(DoubtfulCancel).mobile;
export const DarkDoubtfulCancel: StoryObj = variants(DoubtfulCancel).dark;

export const DoubtfulCancelFirst: StoryObj = story(async ({ canvas, userEvent }) => {
  await handsFree(canvas);
  bench.chat.update({ working: true, turn: "10" }, [said("10", "Fix the last two.")]);
  await bench.starts();
  await bench.ends();
  await bench.goesOn();
  await bench.written("Merge ticket 7.", [{ words: "7", reason: "critical" }]);
  await bench.ends();
  await bench.written("Cancel the turn.", [{ words: "Cancel", reason: "unclear" }]);
  await expect(await canvas.findByRole("heading", { name: "Cancel the agent’s turn?" })).toHaveFocus();
  await expect(canvas.queryByRole("heading", { name: "Is this right?" })).toBeNull();
  await userEvent.click(canvas.getByRole("button", { name: "Keep it going" }));
  await expect(await canvas.findByRole("heading", { name: "Is this right?" })).toHaveFocus();
  await expect(canvas.queryByRole("heading", { name: "Cancel the agent’s turn?" })).toBeNull();
});

export const NoHandsFree: StoryObj = story(async ({ canvas }) => {
  await connected(canvas);
  await expect(canvas.queryByRole("button", { name: "Start hands-free" })).toBeNull();
}, b => { b.readiness = { status: "ready", handsFree: false }; });

export const HardToUndo: StoryObj = story(async ({ canvas, userEvent }) => {
  await connected(canvas);
  await bench.say("Merge ticket 3.", [{ words: "3", reason: "critical" }]);
  await expect(await canvas.findByRole("heading", { name: "Is this right?" })).toHaveFocus();
  await expect(canvas.getByRole("list", { name: "Tickets named" })).toHaveTextContent("#3 Review sample component 3");
  await expect(canvas.getByRole("button", { name: "Hold to answer" })).toBeEnabled();
  await expect(canvas.getByText(/the right number/)).toBeVisible();
  await expect(bench.chat.sent).toEqual([]);
  const text = canvas.getByRole("textbox", { name: "Message to Review component" });
  await userEvent.clear(text);
  await userEvent.type(text, "Merge ticket 4.");
  await expect(canvas.getByRole("list", { name: "Tickets named" })).toHaveTextContent("#4 Review sample component 4");
  await userEvent.click(canvas.getByRole("button", { name: "Send" }));
  await expect(bench.chat.sent.map(p => p.text)).toEqual(["Merge ticket 4."]);
  await waitFor(() => expect(canvas.queryByRole("textbox")).toBeNull());
});

const asking: StoryObj["play"] = async ({ canvas }) => {
  await connected(canvas);
  await bench.say("Merge ticket 3, not 14.", [{ words: "Merge", reason: "unclear" }, { words: "14", reason: "corrected" }, { words: "3", reason: "critical" }]);
  await expect(await canvas.findByRole("button", { name: "Send" })).toBeVisible();
};
export const Asking: StoryObj = story(asking);
export const MobileAsking: StoryObj = variants(Asking).mobile;
export const DarkAsking: StoryObj = variants(Asking).dark;
export const MobileDarkAsking: StoryObj = variants(Asking).mobileDark;

export const Unconfirmed: StoryObj = story(async ({ canvas, userEvent }) => {
  await connected(canvas);
  await bench.say("Only once.");
  await expect(await canvas.findByRole("heading", { name: "Couldn’t confirm that was sent" })).toBeVisible();
  await expect(canvas.getByRole("textbox")).toHaveAttribute("readonly");
  await expect(canvas.getByRole("button", { name: "Hold to answer" })).toBeDisabled();
  await userEvent.click(canvas.getByRole("button", { name: "Try again" }));
  await waitFor(() => expect(canvas.queryByRole("textbox")).toBeNull());
  await expect(bench.chat.sent[1]).toEqual(bench.chat.sent[0]);
}, b => { b.chat.answers = [() => Promise.reject(new VoiceChatError("unknown", "unreachable"))]; });

export const NewSession: StoryObj = story(async ({ canvas, userEvent }) => {
  await connected(canvas);
  await bench.say("Go on.");
  await userEvent.click(await canvas.findByRole("button", { name: "Start and send" }));
  await waitFor(() => expect(bench.chat.sent).toMatchObject([{ action: "continue" }]));
}, b => { b.chat.snapshots["7"].chat = { ...idle, resumable: false }; });

const gettingReady: Readiness = { status: "not_ready", components: [{ kind: "transcription", state: "loading", reason: "" }] };

export const GettingReady: StoryObj = story(async ({ canvas }) => {
  await expect(await canvas.findByText(/Voice is getting ready/)).toBeVisible();
  await expect(canvas.queryByRole("button", { name: "Hold to talk" })).toBeNull();
  await expect(canvas.getByRole("link", { name: "Open in Conversations" })).toHaveAttribute("href", "/?view=chat&chat=7");
  bench.readiness = { status: "ready", handsFree: true };
  bench.desk.readiness.recheck();
  await expect(await talkButton(canvas)).toBeVisible();
}, b => { b.readiness = gettingReady; });

const down: Readiness = { status: "unreachable" };

const lost: StoryObj["play"] = async ({ canvas }) => {
  await connected(canvas);
  bench.readiness = down;
  await bench.stream.receive(new StreamError("lost", "gone"));
  await expect(await canvas.findByText(/The connection to Slop Voice was lost. Can’t reach Slop Voice/)).toBeVisible();
  await expect(canvas.queryByRole("button", { name: "Hold to talk" })).toBeNull();
  await expect(canvas.getByText("Two findings are left.")).toBeInTheDocument();
  await expect(canvas.getByRole("textbox", { name: "Type to Review component" })).not.toHaveFocus();
};
export const Lost: StoryObj = story(lost);
export const MobileLost: StoryObj = variants(Lost).mobile;
export const DarkLost: StoryObj = variants(Lost).dark;
export const MobileDarkLost: StoryObj = variants(Lost).mobileDark;

const missed = (canvas: Canvas) => within(canvas.getByText("Not spoken").closest("article")!);

// Typed while voice is away, answered, and read aloud once it is back.
const recovered: StoryObj["play"] = async context => {
  const { canvas, userEvent } = context;
  await lost(context);
  const box = canvas.getByRole("textbox", { name: "Type to Review component" });
  await userEvent.type(box, "Go on.");
  await userEvent.click(canvas.getByRole("button", { name: "Send" }));
  await expect(bench.chat.sent).toMatchObject([{ text: "Go on.", action: "start" }]);
  await expect(box).toHaveValue("");
  bench.chat.update({}, [said("10", "Go on."), reply("11", "10", "Both findings are fixed.")]);
  await expect(await canvas.findByText("Not spoken")).toBeVisible();
  await expect(missed(canvas).getByRole("button", { name: "Read aloud" })).toBeDisabled();
  await userEvent.type(box, "And the te");
  bench.readiness = { status: "ready", handsFree: true };
  const before = bench.transport.streams.length;
  window.dispatchEvent(new Event("focus"));
  await waitFor(() => expect(bench.transport.streams).toHaveLength(before + 1));
  await bench.connect();
  await expect(await canvas.findByText(/Connected again. The microphone is off/)).toBeVisible();
  await expect(bench.microphones).toBe(0);
  await expect(bench.spoken).toEqual([]);
  await expect(box).toHaveValue("And the te");
  await expect(canvas.getByRole("button", { name: "Hold to talk" })).toBeVisible();
  await expect(missed(canvas).getByRole("button", { name: "Read aloud" })).toBeVisible();
};
export const Recovered: StoryObj = story(async context => {
  await recovered(context);
  const { canvas, userEvent } = context;
  await userEvent.click(missed(canvas).getByRole("button", { name: "Read aloud" }));
  await expect(bench.spoken).toEqual(["Both findings are fixed."]);
  await waitFor(() => expect(canvas.queryByText("Not spoken")).toBeNull());
});
export const MobileRecovered: StoryObj = { ...story(recovered), globals: phone };
export const DarkRecovered: StoryObj = { render: () => <Page dark />, play: recovered };
export const MobileDarkRecovered: StoryObj = { ...DarkRecovered, globals: phone };

// Its words stay, and wait for the chat.
export const ChatAway: StoryObj = story(async context => {
  await lost(context);
  const { canvas, userEvent } = context;
  await userEvent.type(canvas.getByRole("textbox", { name: "Type to Review component" }), "Wait.");
  bench.chat.give({ kind: "status", status: "offline" });
  await expect(await canvas.findByText(/once the conversation is connected again/)).toBeVisible();
  await expect(canvas.getByRole("button", { name: "Send" })).toBeDisabled();
  bench.chat.give({ kind: "status", status: "live" });
  await waitFor(() => expect(canvas.getByRole("button", { name: "Send" })).toBeEnabled());
});

const reloaded: StoryObj["play"] = async ({ canvas }) => {
  await connected(canvas);
  bench.chat.listeners[1].listen({ kind: "status", status: "live" });
  await expect(await canvas.findByRole("heading", { name: "Your last message may not have arrived" })).toBeVisible();
};
const midSend = () => {
  const storage = new MemoryStore();
  storage.set("slop-bot-voice-sending", JSON.stringify([{ chat: "7", requestId: "lost", cursor: "1" }]));
  return storage;
};
export const Reloaded: StoryObj = story(async context => {
  await reloaded(context);
  const { canvas, userEvent } = context;
  await userEvent.click(canvas.getByRole("button", { name: "OK" }));
  await waitFor(() => expect(canvas.queryByText("Your last message may not have arrived")).toBeNull());
});
Reloaded.render = () => <Page storage={midSend()} />;
export const MobileReloaded: StoryObj = { render: () => <Page storage={midSend()} />, play: reloaded, globals: phone };
export const MobileDarkReloaded: StoryObj = { render: () => <Page dark storage={midSend()} />, play: reloaded, globals: phone };

// Once it has been there for long enough to be pressed.
async function press(canvas: Canvas, name: string) {
  await waitFor(() => expect(canvas.getByRole("button", { name })).toHaveAttribute("aria-disabled", "false"));
  canvas.getByRole("button", { name }).click();
}

const heldBack: StoryObj["play"] = async ({ canvas }) => {
  await handsFree(canvas);
  await bench.utters("Run the tests.", [], -26);
  await bench.utters("Then.", [{ words: "Then.", reason: "brief" }], -27);
  await bench.utters("Thank you.", [{ words: "Thank you.", reason: "made_up" }], -30);
  await bench.utters("And the weather tomorrow will be fine, with a light breeze along the coast.", [], -44);
  await expect(await canvas.findByText(/Quieter than usual/)).toBeVisible();
  await expect(canvas.getByRole("button", { name: "End hands-free" }).getBoundingClientRect().bottom).toBeLessThanOrEqual(window.innerHeight);
};
export const HeldBack: StoryObj = story(async context => {
  await heldBack(context);
  const { canvas, userEvent } = context;
  await userEvent.click(canvas.getByRole("button", { name: "2 more not sent" }));
  await press(canvas, "Send “Then.”");
  await press(canvas, "Dismiss “Thank you.”");
  await waitFor(() => expect(canvas.getAllByRole("button", { name: /^Dismiss/ })).toHaveLength(1));
  await expect(canvas.queryByRole("button", { name: "Show only the newest" })).toBeNull();
  await expect(bench.chat.sent.map(({ text }) => text)).toEqual(["Run the tests.", "Then."]);
});
export const MobileHeldBack: StoryObj = { ...story(heldBack), globals: phone };
export const MobileDarkHeldBack: StoryObj = { ...story(heldBack), globals: phone, render: () => <Page dark /> };

const saidAgain: StoryObj["play"] = async ({ canvas }) => {
  await handsFree(canvas);
  bench.desk.personalise({ sensitivity: "off" }); // so that it is heard only once the answer counts
  await bench.utters("Merge ticket 234.", [{ words: "234", reason: "critical" }]);
  bench.sounds();
  await bench.endsQuestion();
  await waitFor(() => expect(bench.isHeard()).toBe(true));
  await bench.utters("No.");
  await bench.utters("No.");
  await expect(await canvas.findByText(/You had just answered a question/)).toBeVisible();
  await expect(bench.chat.sent).toEqual([]);
};
export const SaidAgain: StoryObj = story(saidAgain);
export const MobileDarkSaidAgain: StoryObj = { ...story(saidAgain), globals: phone, render: () => <Page dark /> };

export const Archived: StoryObj = story(async ({ canvas }) => {
  await expect(await canvas.findByText(/This conversation is archived/)).toBeVisible();
  await expect(canvas.queryByRole("button", { name: "Hold to talk" })).toBeNull();
}, b => { b.chat.snapshots["7"].chat = { ...idle, archived: true }; });

export const NoChat: StoryObj = story(async ({ canvas, userEvent }) => {
  await expect(await canvas.findByText("Couldn’t open the conversation.")).toBeVisible();
  bench.chat.openFails = undefined;
  await userEvent.click(canvas.getByRole("button", { name: "Try again" }));
  await expect(await talkButton(canvas)).toBeVisible();
}, b => { b.chat.openFails = new VoiceChatError("unknown", "unreachable"); });

export const LastUsed: StoryObj = {
  render: () => <Page path="/?view=voice" />,
  play: async ({ canvas }) => {
    await expect(await canvas.findByRole("link", { name: "Full history in Conversations" })).toHaveAttribute("href", "/?view=chat&chat=7");
  },
};

export const NothingYet: StoryObj = {
  render: () => <Page path="/?view=voice" set={b => { b.chat.recent = []; }} />,
  play: async ({ canvas, userEvent }) => {
    await userEvent.click(await canvas.findByRole("link", { name: "Start one" }));
    await expect(await canvas.findByRole("button", { name: "Create conversation" })).toBeVisible();
  },
};

export const NotSetUp: StoryObj = {
  render: () => <Example path="/?view=voice&chat=7" initial={{ state: "connected", snapshot }} />,
  play: async ({ canvas }) => {
    await expect(await canvas.findByText(/Voice isn’t set up/)).toBeVisible();
  },
};

// Elsewhere in the console the entry comes and goes with voice, and leads to
// the chat that was open.
export const Navigation: StoryObj = {
  render: () => <Page path="/?view=settings" set={b => { b.readiness = gettingReady; }} />,
  play: async ({ canvas }) => {
    await canvas.findByRole("link", { name: "Settings" });
    await expect(canvas.queryByRole("link", { name: "Voice" })).toBeNull();
    bench.readiness = { status: "ready", handsFree: true };
    bench.desk.readiness.recheck();
    await expect(await canvas.findByRole("link", { name: "Voice" })).toHaveAttribute("href", "/?view=voice");
    await expect(bench.transport.streams).toHaveLength(0);
  },
};

export const FromAConversation: StoryObj = {
  render: () => <Page path="/?view=chat&chat=7" />,
  play: async ({ canvas }) => {
    await expect(await canvas.findByRole("link", { name: "Voice" })).toHaveAttribute("href", "/?view=voice&chat=7");
  },
};

// By touch: the list, a choice, and a new one.
export const Switching: StoryObj = story(async ({ canvas, userEvent }) => {
  await connected(canvas);
  await userEvent.click(canvas.getByRole("link", { name: "Review component. Change conversation" }));
  await expect(await canvas.findByRole("link", { name: /Slop Voice planning.*Working/ })).toBeVisible();
  await userEvent.click(canvas.getByRole("link", { name: /Slop Voice planning/ }));
  await expect(await canvas.findByText("Now in Slop Voice planning. Still working.")).toBeVisible();
  await expect(bench.announced).toEqual(["Now in Slop Voice planning. Still working."]);
  await userEvent.click(canvas.getByRole("link", { name: "Slop Voice planning. Change conversation" }));
  await userEvent.click(await canvas.findByRole("button", { name: "New conversation" }));
  await expect(await canvas.findByText("New conversation: New chat.")).toBeVisible();
}, others);

const which: StoryObj["play"] = async ({ canvas }) => {
  await connected(canvas);
  await bench.say("Switch to the slop chat.");
  await expect(await canvas.findByRole("heading", { name: "Which conversation?" })).toHaveFocus();
  await expect(canvas.getByRole("button", { name: /^Slop Factory review/ })).toBeVisible();
};
export const Which: StoryObj = story(async context => {
  await which(context);
  const { canvas, userEvent } = context;
  await userEvent.click(canvas.getByRole("button", { name: /^Slop Voice planning/ }));
  await expect(await canvas.findByText(/^Now in Slop Voice planning/)).toBeVisible();
}, others);
export const MobileWhich: StoryObj = { ...story(which, others), globals: phone };
export const MobileDarkWhich: StoryObj = { render: () => <Page dark set={others} />, play: which, globals: phone };

export const OfferedTheOnlyOther: StoryObj = story(async ({ canvas, userEvent }) => {
  await connected(canvas);
  await bench.say("Switch to another chat.");
  await expect(await canvas.findByRole("heading", { name: "Switch to this one?" })).toHaveFocus();
  await userEvent.click(canvas.getByRole("button", { name: /^Slop Voice planning/ }));
  await expect(await canvas.findByText(/^Now in Slop Voice planning/)).toBeVisible();
}, set => { set.chat.add({ id: "8", title: "Slop Voice planning" }); });

// Scrolled away, or under the card's sticky buttons.
function hidden(button: HTMLElement) {
  const { left, top, bottom } = button.getBoundingClientRect();
  return [top + 2, bottom - 2].some(y => !button.contains(document.elementFromPoint(left + 10, y)));
}

const near: StoryObj["play"] = async ({ canvas }) => {
  await handsFree(canvas);
  await bench.utters("Switch to the long road chat.");
  await expect(await canvas.findByRole("heading", { name: "No conversation is called “long road”" })).toHaveFocus();
  const choices = canvas.getAllByRole("button", { name: /^Long / });
  await expect(choices).toHaveLength(3);
  const ways = ["Cancel", "End hands-free"].map(name => canvas.getByRole("button", { name }));
  await expect([...choices, ...ways].filter(hidden)).toEqual([]);
};
const nearAnswered: StoryObj["play"] = async context => {
  await near(context);
  const { canvas, userEvent } = context;
  await userEvent.click(canvas.getByRole("button", { name: "Cancel" }));
  await waitFor(() => expect(canvas.queryByRole("heading", { name: /^No conversation/ })).toBeNull());
};
export const HandsFreeNear: StoryObj = story(nearAnswered, nearLongRoad);
export const MobileHandsFreeNear: StoryObj = { ...story(near, nearLongRoad), globals: phone };
export const MobileDarkHandsFreeNear: StoryObj = variants(MobileHandsFreeNear, nearLongRoad).mobileDark;
export const ShortMobileHandsFreeNear: StoryObj = { ...MobileHandsFreeNear, globals: shortPhone };

export const NoneByThatName: StoryObj = story(async ({ canvas, userEvent }) => {
  await connected(canvas);
  await bench.say("Switch to the invoices chat.");
  await expect(await canvas.findByRole("heading", { name: "No conversation is called “invoices”" })).toBeVisible();
  await userEvent.click(canvas.getByRole("button", { name: "Send as a message" }));
  await waitFor(() => expect(bench.chat.sent.map(p => p.text)).toEqual(["Switch to the invoices chat."]));
}, others);

export const DoubtfulCommand: StoryObj = story(async ({ canvas, userEvent }) => {
  await connected(canvas);
  await bench.say("New chat for ticket 3.", [{ words: "3", reason: "unclear" }]);
  await expect(await canvas.findByRole("list", { name: "Tickets named" })).toHaveTextContent("#3 Review sample component 3");
  await userEvent.click(canvas.getByRole("button", { name: "Go ahead" }));
  await waitFor(() => expect(bench.chat.created).toMatchObject([{ title: "Ticket #3" }]));
});

export const NoneForATicket: StoryObj = story(async ({ canvas, userEvent }) => {
  await connected(canvas);
  await bench.say("Open the chat for ticket 7.");
  await userEvent.click(await canvas.findByRole("button", { name: "Start" }));
  await waitFor(() => expect(bench.chat.created).toMatchObject([{ title: "Ticket #7" }]));
});
export const PhoneQuestionStoppable: StoryObj = { ...HandsFreeQuestion, globals: phone, play: async ({ canvas }) => {
  await handsFree(canvas);
  await bench.utters("Merge ticket 7.", [{ words: "7", reason: "critical" }]);
  bench.sounds();
  const word = await canvas.findByText("“Stop” only");
  await expect(word.scrollWidth).toBeLessThanOrEqual(word.clientWidth);
} };
