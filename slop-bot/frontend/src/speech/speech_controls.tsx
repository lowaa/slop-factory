import { type ReactNode, useId, useLayoutEffect } from "react";
import { Mic, Square, Volume2, VolumeX } from "lucide-react";
import { Button } from "@slop-factory/ui";
import type { useSpeech } from "./use_speech";
import "./speech_controls.scss";

const status = {
  idle: "Microphone off",
  requesting: "Starting microphone…",
  recording: "Recording",
  queued: "Starting playback…",
  speaking: "Reading aloud",
};

type Speech = ReturnType<typeof useSpeech>;

function Playback({ speech, text, note, options }: { speech: Speech; text: string; note: string; options?: ReactNode }) {
  const { playback } = speech.provider;
  if (!playback) return <p>Read aloud isn’t available in this browser.</p>;
  return (
    <div className="speech__playback">
      <details open={!options}>
        <summary>Playback settings</summary>
        {options}
        <div className="speech__options">
          <label>Voice
            <select value={speech.voice} onChange={event => speech.setVoice(event.target.value)} disabled={speech.reading}>
              <option value="">Browser default</option>
              {speech.voices.map(({ id, label }) => <option key={id} value={id}>{label}</option>)}
            </select>
          </label>
          <label>Speed
            <select value={speech.rate} onChange={event => speech.setRate(Number(event.target.value))} disabled={speech.reading}>
              {[0.75, 1, 1.25, 1.5, 2].map(rate => <option key={rate} value={rate}>{rate}×</option>)}
            </select>
          </label>
        </div>
      </details>
      <div className="speech__actions">
        <Button
          variant={speech.reading ? "danger" : "tonal"}
          disabled={speech.muted || (!speech.reading && (!text.trim() || speech.listening))}
          aria-describedby={note}
          onClick={() => speech.reading ? speech.stop() : speech.read(text)}
        >
          {speech.reading ? <><Square aria-hidden size={18} /> Stop playback</> : <><Volume2 aria-hidden size={18} /> Read aloud</>}
        </Button>
        <Button aria-pressed={speech.muted} onClick={() => speech.mute(!speech.muted)}>
          <VolumeX aria-hidden size={18} /> Mute
        </Button>
      </div>
    </div>
  );
}

export function SpeechControls({ speech, text, busy, handsFree, children, options }: {
  speech: Speech; text: string; busy?: boolean; handsFree?: boolean; children?: ReactNode; options?: ReactNode;
}) {
  const note = useId();
  const { dictation, playback, unavailableReason } = speech.provider;
  useLayoutEffect(() => speech.stop, [speech.stop]);
  if (!dictation && !playback) {
    return <p>{unavailableReason ?? "Speech isn’t available in this browser."} You can still type and read.</p>;
  }
  return (
    <fieldset className="speech">
      <legend>Speech</legend>
      {playback && <p id={note}>{playback.disclosure}</p>}
      {dictation ? (
        <>
          <label className="speech__consent">
            <input type="checkbox" checked={speech.allowed} onChange={event => speech.allow(event.target.checked)} />
            {dictation.disclosure}
          </label>
          {!handsFree && <div className="speech__actions">
            <Button
              variant={speech.listening ? "danger" : "tonal"}
              disabled={!speech.allowed || busy}
              onClick={speech.listening ? speech.stop : speech.dictate}
            >
              {speech.listening ? <><Square aria-hidden size={18} /> Stop dictation</> : <><Mic aria-hidden size={18} /> Dictate</>}
            </Button>
            {speech.reading && <span>Dictating stops playback</span>}
          </div>}
        </>
      ) : <p>Dictation isn’t available in this browser.</p>}
      <output className="speech__status" data-listening={speech.listening}>
        {speech.error || status[speech.activity]}
      </output>
      {children}
      <Playback speech={speech} text={text} note={note} options={options} />
    </fieldset>
  );
}
