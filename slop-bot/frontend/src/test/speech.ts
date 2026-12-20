import type { SpeechProvider } from "../speech/provider";

export const simulated: SpeechProvider = {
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
