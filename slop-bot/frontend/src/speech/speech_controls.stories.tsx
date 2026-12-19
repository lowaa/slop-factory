import { useLayoutEffect, useState } from "react";
import type { Meta, StoryObj } from "@storybook/react-vite";
import { expect } from "storybook/test";
import type { SpeechProvider } from "./provider";
import { SpeechControls } from "./speech_controls";
import { useSpeech } from "./use_speech";

const simulated: SpeechProvider = {
  dictation: {
    disclosure: "Allow the browser to send microphone audio to its speech service for dictation.",
    listen: ({ started }) => started(),
  },
  playback: {
    disclosure: "Your browser may send this text to a speech service to read it aloud.",
    watchVoices(update) {
      update([{ id: "sample", label: "Sample English voice (en) · Local" }]);
      return () => {};
    },
    speak: ({ started }) => started(),
  },
};

function Example({ provider = simulated, dark = false }: { provider?: SpeechProvider; dark?: boolean }) {
  const [draft, setDraft] = useState("Two tasks are ready for review.");
  const speech = useSpeech(provider, setDraft);
  useLayoutEffect(() => {
    document.documentElement.dataset.theme = dark ? "dark" : "light";
    return () => { delete document.documentElement.dataset.theme; };
  }, [dark]);
  return (
    <main style={{ maxWidth: "34rem" }}>
      <label>
        Draft
        <textarea
          style={{ display: "block", width: "100%", padding: "0.5rem", marginBottom: "1rem", font: "inherit" }}
          value={draft}
          onChange={event => setDraft(event.target.value)}
        />
      </label>
      <SpeechControls speech={speech} text={draft} />
    </main>
  );
}

export default {
  title: "Speech/Controls",
  parameters: {
    layout: "padded",
    viewport: { options: { phone: { name: "Phone", styles: { width: "320px", height: "680px" } } } },
  },
} satisfies Meta;

const phone = { viewport: { value: "phone" } };

export const Keyboard: StoryObj = {
  render: () => <Example />,
  play: async ({ canvas, userEvent }) => {
    await expect(canvas.getByRole("button", { name: "Dictate" })).toBeDisabled();
    await userEvent.click(canvas.getByRole("checkbox"));
    await userEvent.tab();
    await userEvent.keyboard("{Enter}");
    await expect(canvas.getByRole("status")).toHaveTextContent("Recording");
    await expect(canvas.getByRole("button", { name: "Stop dictation" })).toHaveFocus();
    await userEvent.keyboard(" ");
    await expect(canvas.getByRole("status")).toHaveTextContent("Microphone off");
    await userEvent.click(canvas.getByRole("button", { name: "Read aloud" }));
    await expect(canvas.getByRole("status")).toHaveTextContent("Reading aloud");
    await userEvent.tab();
    await userEvent.keyboard(" ");
    await expect(canvas.getByRole("button", { name: "Mute" })).toHaveAttribute("aria-pressed", "true");
    await expect(canvas.getByRole("button", { name: "Read aloud" })).toBeDisabled();
  },
};

export const MobileRecording: StoryObj = {
  globals: phone,
  render: () => <Example dark />,
  play: async ({ canvas, userEvent }) => {
    await userEvent.click(canvas.getByRole("checkbox"));
    await userEvent.click(canvas.getByRole("button", { name: "Dictate" }));
    await expect(canvas.getByRole("status")).toHaveTextContent("Recording");
    await expect(canvas.getByRole("button", { name: "Stop dictation" })).toBeVisible();
    await expect(window.innerWidth).toBe(320);
    await expect(document.documentElement.scrollWidth).toBe(window.innerWidth);
  },
};

export const TextOnly: StoryObj = {
  globals: phone,
  render: () => <Example provider={{}} />,
  play: async ({ canvas, userEvent }) => {
    await expect(canvas.getByText(/still type and read/)).toBeVisible();
    const draft = canvas.getByRole("textbox");
    await userEvent.clear(draft);
    await userEvent.type(draft, "Typed");
    await expect(draft).toHaveValue("Typed");
  },
};
