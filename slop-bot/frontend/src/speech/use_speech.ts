import { useCallback, useLayoutEffect, useRef, useState } from "react";
import type { Operation, SpeechProvider, Voice } from "./provider";

type Activity = "idle" | "requesting" | "recording" | "queued" | "speaking";

type Kind = "recording" | "speaking";

function useOperation(provider: SpeechProvider) {
  const active = useRef<{ controller: AbortController; kind: Kind } | null>(null);
  const mounted = useRef<SpeechProvider | null>(null);
  const [activity, setActivity] = useState<Activity>("idle");
  const [error, setError] = useState("");

  const stop = useCallback(() => {
    const current = active.current;
    // abort() and cancel() can synchronously dispatch terminal events.
    active.current = null;
    current?.controller.abort();
    setActivity("idle");
  }, []);

  useLayoutEffect(() => {
    mounted.current = provider;
    const hide = () => { if (document.hidden) stop(); };
    document.addEventListener("visibilitychange", hide);
    window.addEventListener("pagehide", stop);
    return () => {
      mounted.current = null;
      stop();
      document.removeEventListener("visibilitychange", hide);
      window.removeEventListener("pagehide", stop);
    };
  }, [provider, stop]);

  function start(kind: Kind, run: (op: Operation & { ended: (resume?: () => void) => void }) => void) {
    if (mounted.current !== provider || document.hidden) return;
    stop();
    setError("");
    setActivity(kind === "recording" ? "requesting" : "queued");
    const session = new AbortController();
    active.current = { controller: session, kind };
    const current = () => active.current?.controller === session;
    const failed = (message: string) => {
      if (!current()) return;
      stop();
      setError(message);
    };
    try {
      run({
        signal: session.signal,
        started: () => { if (current()) setActivity(kind); },
        failed,
        ended: resume => {
          if (!current()) return;
          active.current = null;
          setActivity("idle");
          resume?.();
        },
      });
    } catch (cause) {
      failed(cause instanceof DOMException && cause.name === "NotAllowedError"
        ? "Speech permission denied. Check permissions or type instead."
        : "Couldn’t start speech. Try again or type instead.");
    }
  }

  function stopIf(kind: Kind) {
    if (active.current?.kind === kind) stop();
  }

  return { activity, error, stop, start, stopIf };
}

export function useSpeech(provider: SpeechProvider, onTranscript: (text: string) => void) {
  const transcript = useRef(onTranscript);
  useLayoutEffect(() => { transcript.current = onTranscript; });
  const { dictation, playback } = provider;
  const { activity, error, start, stop, stopIf } = useOperation(provider);
  // Retained callbacks must observe revocation even before the next render.
  const permission = useRef<{ consent?: SpeechProvider["dictation"]; muted: boolean }>({ muted: false });
  const [{ consent, muted }, setSettings] = useState<typeof permission.current>({ muted: false });
  const [voices, setVoices] = useState<Voice[]>([]);
  const [selected, setVoice] = useState("");
  const voice = voices.some(item => item.id === selected) ? selected : "";
  const [rate, setRate] = useState(1);
  const allowed = !!dictation && consent === dictation;
  const listening = activity === "requesting" || activity === "recording";
  const reading = activity === "queued" || activity === "speaking";

  useLayoutEffect(() => playback?.watchVoices(setVoices), [playback]);

  function allow(value: boolean) {
    permission.current = { ...permission.current, consent: value ? dictation : undefined };
    setSettings(permission.current);
    if (!value) stopIf("recording");
  }

  function mute(value: boolean) {
    permission.current = { ...permission.current, muted: value };
    setSettings(permission.current);
    if (value) stopIf("speaking");
  }

  function dictate() {
    if (!dictation || permission.current.consent !== dictation) return;
    start("recording", op => dictation.listen({
      ...op,
      final(text) {
        if (op.signal.aborted) return;
        stop();
        if (text) transcript.current(text);
      },
    }));
  }

  function read(text: string, resume?: () => void) {
    if (!playback || permission.current.muted || !text.trim()) return;
    start("speaking", op => playback.speak({ ...op, text, voice, rate, ended: () => op.ended(resume) }));
  }

  return {
    provider, activity, error, stop, allowed, allow, listening, dictate, reading, read,
    muted, mute, voices, voice, setVoice, rate, setRate,
  };
}
