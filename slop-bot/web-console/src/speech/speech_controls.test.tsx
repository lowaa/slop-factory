import { act, render, renderHook, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, expect, it, vi } from "vitest";
import { browserSpeech } from "./browser";
import { SpeechControls } from "./speech_controls";
import { useSpeech } from "./use_speech";

class Microphone extends EventTarget {
  start = vi.fn();
  abort = vi.fn();

  result(transcript: string, isFinal = true) {
    const results = [{ isFinal, 0: { transcript } }];
    this.dispatchEvent(Object.assign(new Event("result"), { results, resultIndex: 0 }));
  }
}

class Utterance extends EventTarget {
  text: string;
  constructor(text: string) {
    super();
    this.text = text;
  }
}

function setup() {
  const microphones: Microphone[] = [];
  const synthesis = Object.assign(new EventTarget(), {
    speak: vi.fn<(utterance: Utterance) => void>(),
    cancel: vi.fn(),
    getVoices: vi.fn<() => unknown[]>(() => []),
  });
  vi.stubGlobal("isSecureContext", true);
  vi.stubGlobal("webkitSpeechRecognition", class extends Microphone {
    constructor() {
      super();
      microphones.push(this);
    }
  });
  vi.stubGlobal("speechSynthesis", synthesis);
  vi.stubGlobal("SpeechSynthesisUtterance", Utterance);
  const provider = browserSpeech();
  const transcript = vi.fn();
  function Example() {
    return <SpeechControls speech={useSpeech(provider, transcript)} text="Sample reply" />;
  }
  const view = render(<Example />);
  const user = userEvent.setup();
  const click = (name: string) => user.click(screen.getByRole("button", { name }));
  const consent = () => user.click(screen.getByRole("checkbox"));
  return { ...view, user, consent, click, microphones, synthesis, transcript };
}

function emit(target: EventTarget, name: string, error?: string) {
  act(() => { target.dispatchEvent(Object.assign(new Event(name), { error })); });
}

const status = () => screen.getByRole("status").textContent;

afterEach(() => {
  vi.restoreAllMocks();
  vi.unstubAllGlobals();
});

it("detects secure context and each capability independently", () => {
  vi.stubGlobal("isSecureContext", true);
  expect(browserSpeech()).toEqual({});
  vi.stubGlobal("SpeechRecognition", Microphone);
  expect(browserSpeech().dictation).toBeDefined();
  expect(browserSpeech().playback).toBeUndefined();
  vi.stubGlobal("SpeechRecognition", undefined);
  vi.stubGlobal("speechSynthesis", new EventTarget());
  vi.stubGlobal("SpeechSynthesisUtterance", Utterance);
  expect(browserSpeech().playback).toBeUndefined();
  vi.stubGlobal("speechSynthesis", Object.assign(new EventTarget(), { speak: vi.fn(), cancel: vi.fn() }));
  expect(browserSpeech().playback).toBeDefined();
  expect(browserSpeech().dictation).toBeUndefined();
  vi.stubGlobal("SpeechRecognition", Microphone);
  vi.stubGlobal("isSecureContext", false);
  expect(browserSpeech()).toEqual({ unavailableReason: expect.stringContaining("HTTPS") });
});

it("requires opt-in and a gesture, returns one final text and never records or persists audio", async () => {
  const persist = vi.spyOn(Storage.prototype, "setItem");
  const recorder = vi.fn();
  vi.stubGlobal("MediaRecorder", recorder);
  const { microphones, transcript, click, consent } = setup();
  expect(screen.getByLabelText(/send microphone audio/)).toBeDefined();
  await click("Dictate");
  await consent();
  expect(microphones).toHaveLength(0);
  await click("Dictate");
  const [mic] = microphones;
  expect(mic.start).toHaveBeenCalledOnce();
  expect(status()).toContain("Starting microphone");
  emit(mic, "start");
  expect(status()).toBe("Recording");
  act(() => mic.result("partial", false));
  expect(transcript).not.toHaveBeenCalled();
  act(() => mic.result("  draft  "));
  expect(mic.abort).toHaveBeenCalledOnce();
  act(() => mic.result("duplicate"));
  emit(mic, "end");
  expect(transcript.mock.calls).toEqual([["draft"]]);
  expect(status()).toBe("Microphone off");
  expect(recorder).not.toHaveBeenCalled();
  expect(persist).not.toHaveBeenCalled();
});

it("aborts pending permission, rejects late results and stops on revocation or unmount", async () => {
  const { consent, click, microphones, transcript, unmount } = setup();
  await consent();
  await click("Dictate");
  await click("Stop dictation");
  const [first] = microphones;
  expect(first.abort).toHaveBeenCalledOnce();
  await click("Dictate");
  emit(first, "start");
  expect(first.abort).toHaveBeenCalledTimes(2);
  act(() => first.result("stale"));
  emit(first, "error", "aborted");
  expect(status()).toContain("Starting microphone");
  emit(microphones[1], "start");
  await consent();
  expect(microphones[1].abort).toHaveBeenCalledOnce();
  await consent();
  await click("Dictate");
  unmount();
  expect(microphones[2].abort).toHaveBeenCalledOnce();
  act(() => microphones[2].result("late"));
  expect(transcript).not.toHaveBeenCalled();
});

it("stops on hide or page exit and never starts or resumes in the background", async () => {
  const { consent, click, microphones } = setup();
  const hidden = vi.spyOn(document, "hidden", "get").mockReturnValue(false);
  await consent();
  await click("Dictate");
  emit(microphones[0], "start");
  hidden.mockReturnValue(true);
  emit(document, "visibilitychange");
  expect(microphones[0].abort).toHaveBeenCalledOnce();
  await click("Dictate");
  hidden.mockReturnValue(false);
  emit(document, "visibilitychange");
  expect(microphones).toHaveLength(1);
  await click("Dictate");
  emit(window, "pagehide");
  expect(microphones[1].abort).toHaveBeenCalledOnce();
});

it.each([
  ["not-allowed", "denied"],
  ["network", "Dictation failed"],
  ["no-speech", "No speech detected"],
])("reports %s and allows a fresh attempt", async (error, message) => {
  const { consent, click, microphones } = setup();
  await consent();
  await click("Dictate");
  emit(microphones[0], "error", error);
  emit(microphones[0], "end");
  expect(status()).toContain(message);
  expect(microphones[0].abort).toHaveBeenCalledOnce();
  await click("Dictate");
  expect(microphones[1].start).toHaveBeenCalledOnce();
});

it("applies late voice choices and speed, stops on mute and ignores stale playback events", async () => {
  const { synthesis, click, user, unmount } = setup();
  const voice = { voiceURI: "test", name: "Test", lang: "en", localService: true };
  synthesis.getVoices.mockReturnValue([voice]);
  emit(synthesis, "voiceschanged");
  await user.selectOptions(screen.getByLabelText("Voice"), "test");
  await user.selectOptions(screen.getByLabelText("Speed"), "1.5");
  await click("Read aloud");
  const first = synthesis.speak.mock.calls[0][0];
  expect(first).toMatchObject({ text: "Sample reply", voice, lang: "en", rate: 1.5 });
  emit(first, "start");
  expect(status()).toBe("Reading aloud");
  await click("Mute");
  expect(synthesis.cancel).toHaveBeenCalledOnce();
  await click("Read aloud");
  expect(synthesis.speak).toHaveBeenCalledOnce();
  await click("Mute");
  await click("Read aloud");
  emit(first, "end");
  emit(first, "error", "interrupted");
  expect(status()).toContain("Starting playback");
  await click("Stop playback");
  expect(synthesis.cancel).toHaveBeenCalledTimes(2);
  await click("Read aloud");
  unmount();
  expect(synthesis.cancel).toHaveBeenCalledTimes(3);
  synthesis.getVoices.mockClear();
  emit(synthesis, "voiceschanged");
  expect(synthesis.getVoices).not.toHaveBeenCalled();
});

it("handles playback errors, interruption and completion before dictating over a new reply", async () => {
  const { consent, click, synthesis, microphones } = setup();
  synthesis.speak.mockImplementationOnce(() => { throw new Error("provider failure"); });
  await click("Read aloud");
  expect(status()).toContain("Couldn’t start");
  await click("Read aloud");
  emit(synthesis.speak.mock.calls[1][0], "error", "interrupted");
  expect(status()).toBe("Playback interrupted.");
  await click("Read aloud");
  emit(synthesis.speak.mock.calls[2][0], "end");
  expect(status()).toBe("Microphone off");
  await consent();
  await click("Read aloud");
  synthesis.cancel.mockClear();
  await click("Dictate");
  expect(synthesis.cancel).toHaveBeenCalledBefore(microphones[0].start);
  await click("Read aloud");
  expect(synthesis.speak).toHaveBeenCalledTimes(4);
});

it("checks current consent and mute even for actions retained by a caller", () => {
  const listen = vi.fn();
  const speak = vi.fn();
  const provider = {
    dictation: { disclosure: "Permission", listen },
    playback: { disclosure: "Speech", speak, watchVoices: () => () => {} },
  };
  const { result } = renderHook(() => useSpeech(provider, vi.fn()));
  act(() => result.current.allow(true));
  const { read, dictate } = result.current;
  act(() => result.current.allow(false));
  act(() => result.current.mute(true));
  act(() => {
    dictate();
    read("late");
  });
  expect(listen).not.toHaveBeenCalled();
  expect(speak).not.toHaveBeenCalled();
});
