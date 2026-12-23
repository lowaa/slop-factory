export type Operation = {
  signal: AbortSignal;
  started: () => void;
  failed: (message: string) => void;
};

export type Voice = { id: string; label: string };

export interface SpeechProvider {
  dictation?: {
    disclosure: string;
    listen: (operation: Operation & { final: (text: string) => void }) => void;
  };
  playback?: {
    disclosure: string;
    watchVoices: (update: (voices: Voice[]) => void) => () => void;
    speak: (operation: Operation & {
      text: string;
      voice: string;
      rate: number;
      ended: () => void;
    }) => void;
  };
  unavailableReason?: string;
}
