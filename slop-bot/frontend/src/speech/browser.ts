import type { SpeechProvider } from "./provider";

interface RecognitionEvents {
  start: Event;
  result: SpeechRecognitionEvent;
  error: SpeechRecognitionErrorEvent;
  end: Event;
}

interface Recognition {
  start(): void;
  abort(): void;
  addEventListener<K extends keyof RecognitionEvents>(type: K, listener: (event: RecognitionEvents[K]) => void): void;
}

type SpeechWindow = Window & typeof globalThis & {
  SpeechRecognition?: new () => Recognition;
  webkitSpeechRecognition?: new () => Recognition;
};

const unheard = "No speech detected. Try again or type instead.";

function dictation(Recognize: new () => Recognition): SpeechProvider["dictation"] {
  return {
    disclosure: "Allow the browser to send microphone audio to its speech service for dictation.",
    listen({ signal, started, final, failed }) {
      const recognition = new Recognize();
      const abort = () => recognition.abort();
      signal.addEventListener("abort", abort, { once: true });
      // A permission prompt can outlive the foreground session.
      recognition.addEventListener("start", () => signal.aborted ? abort() : started());
      recognition.addEventListener("result", ({ results, resultIndex }) => {
        const result = results[resultIndex];
        if (!result?.isFinal) return;
        const text = result[0]?.transcript.trim();
        if (text) final(text);
        else failed(unheard);
      });
      recognition.addEventListener("error", ({ error }) => {
        if (error === "not-allowed" || error === "service-not-allowed") {
          failed("Microphone access denied. Check permissions or type instead.");
        } else {
          failed(error === "no-speech" ? unheard : "Dictation failed. Try again or type instead.");
        }
      });
      recognition.addEventListener("end", () => failed(unheard));
      recognition.start();
    },
  };
}

function playback(synthesis: SpeechSynthesis, Utterance: typeof SpeechSynthesisUtterance): SpeechProvider["playback"] {
  return {
    disclosure: "Your browser may send this text to a speech service to read it aloud.",
    watchVoices(update) {
      const refresh = () => {
        let voices: SpeechSynthesisVoice[];
        try {
          voices = synthesis.getVoices();
        } catch {
          // The default voice can still work if enumeration is unavailable.
          voices = [];
        }
        update(voices.map(voice => ({
          id: voice.voiceURI,
          label: `${voice.name} (${voice.lang}) · ${voice.localService ? "Local" : "Online"}`,
        })));
      };
      refresh();
      synthesis.addEventListener("voiceschanged", refresh);
      return () => synthesis.removeEventListener("voiceschanged", refresh);
    },
    speak({ text, voice, rate, signal, started, ended, failed }) {
      const utterance = new Utterance(text);
      if (voice) {
        const selected = synthesis.getVoices().find(item => item.voiceURI === voice);
        if (!selected) return failed("Voice unavailable. Choose another voice.");
        utterance.voice = selected;
        utterance.lang = selected.lang;
      }
      utterance.rate = rate;
      utterance.addEventListener("start", started);
      utterance.addEventListener("end", ended);
      utterance.addEventListener("error", ({ error }) => {
        failed(error === "interrupted" || error === "canceled" ? "Playback interrupted." : "Read aloud failed.");
      });
      signal.addEventListener("abort", () => synthesis.cancel(), { once: true });
      synthesis.speak(utterance);
    },
  };
}

export function browserSpeech(): SpeechProvider {
  if (typeof window === "undefined" || !window.isSecureContext) {
    return { unavailableReason: "Speech needs a secure connection. Use HTTPS or localhost." };
  }
  const browser: SpeechWindow = window;
  const Recognize = browser.SpeechRecognition ?? browser.webkitSpeechRecognition;
  const { speechSynthesis, SpeechSynthesisUtterance } = browser;
  return {
    dictation: typeof Recognize === "function" ? dictation(Recognize) : undefined,
    playback: typeof SpeechSynthesisUtterance === "function"
      && typeof speechSynthesis?.speak === "function"
      && typeof speechSynthesis.cancel === "function"
      && typeof speechSynthesis.addEventListener === "function"
      && typeof speechSynthesis.removeEventListener === "function"
      ? playback(speechSynthesis, SpeechSynthesisUtterance)
      : undefined,
  };
}
