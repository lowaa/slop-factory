import { useCallback, useEffectEvent, useLayoutEffect, useRef, useState } from "react";
import Button from "@slop-factory/ui/button";
import type { Entry } from "../../../webapi/gen/slopbot/web/v1/web_pb";
import type { Input } from "../uploads";
import { browserSpeech } from "./browser";
import type { SpeechProvider } from "./provider";
import { attentionText, command, prose } from "./readout";
import { SpeechControls } from "./speech_controls";
import { useSpeech } from "./use_speech";

interface Props {
  provider?: SpeechProvider;
  reply?: Entry;
  attention?: number;
  status?: string;
  decision?: string;
  kind: "message" | "answer";
  inputs?: Input[];
  target: string;
  text: string;
  dictated?: boolean;
  disabled: boolean;
  busy: boolean;
  dictate: (text: string) => void;
  confirm: () => void;
}

type Speech = ReturnType<typeof useSpeech>;
type Proposal = Pick<Props, "target" | "text" | "inputs"> & { fromLoop?: boolean };

function Review({ speech, props, cancel }: { speech: Speech; props: Props; cancel: () => void }) {
  const { target, text, disabled, confirm, kind } = props;
  const [ready, setReady] = useState(false);
  const summary = target + ". " + text;
  const audible = !!speech.provider.playback && !speech.muted && prose(text) === text && prose(target) === target;
  const stop = speech.stop;
  const play = useEffectEvent(() => speech.read(summary, () => setReady(true)));
  useLayoutEffect(() => {
    if (audible) play();
    return stop;
  }, [audible, stop]);
  return (
    <section className="voice-review">
      {speech.reading && <output>Reading aloud</output>}
      <strong>{target}</strong>
      <p>{text}</p>
      {!audible && <p>Readback limited to the screen. Check the full text and target.</p>}
      {speech.error && <p role="alert">{speech.error}</p>}
      <div className="speech__actions">
        <Button onClick={cancel}>Cancel review</Button>
        <Button variant="primary" disabled={disabled || (audible && !ready)} onClick={() => { cancel(); confirm(); }}>
          Confirm {kind}
        </Button>
      </div>
    </section>
  );
}

function useAnnouncements(speech: Speech, props: Props, reply: string, handsFree: boolean) {
  const [automatic, setAutomatic] = useState(false);
  const [announce, setAnnounce] = useState(false);
  const position = props.reply?.position;
  const count = props.attention ?? 0;
  const previous = useRef({ position, count });
  useLayoutEffect(() => {
    const last = previous.current;
    previous.current = { position, count };
    if ((props.dictated && !props.busy) || speech.reading || (speech.listening && !handsFree)) return;
    const next = position && position !== last.position && (handsFree || automatic) ? reply : "";
    const notice = announce && count > last.count ? attentionText(count) + "." : "";
    const message = [notice, next].filter(Boolean).join(" ");
    if (message) speech.read(message, handsFree ? speech.dictate : undefined);
  });
  const controls = speech.provider.playback && props.kind === "message" && <>
    <label className="speech__consent">
      <input type="checkbox" checked={automatic} onChange={e => setAutomatic(e.target.checked)} />
      Read new replies automatically
    </label>
    <label className="speech__consent">
      <input type="checkbox" checked={announce} onChange={e => setAnnounce(e.target.checked)} />
      Announce increases in attention count
    </label>
  </>;
  return { controls, setAutomatic };
}

function replyText(reply: Entry | undefined, full: boolean) {
  return reply?.kind === "assistant" ? prose(reply.text, full) : "";
}

function stale(review: Proposal, props: Props) {
  return props.inputs !== review.inputs || props.target !== review.target || props.text !== review.text || props.busy;
}

function Panel({ props, close }: { props: Props; close: () => void }) {
  const [browser] = useState(browserSpeech);
  const provider = props.provider ?? browser;
  const [full, setFull] = useState(false);
  const [loop, setLoop] = useState(false);
  const [review, setReview] = useState<Proposal>();
  if (review && stale(review, props)) setReview(undefined);
  const reply = replyText(props.reply, full);
  const speech = useSpeech(provider, heard);
  const handsFree = loop && speech.activity !== "idle";
  if (loop && !handsFree) setLoop(false);
  const halt = speech.stop;
  useLayoutEffect(() => {
    if (loop && (!speech.allowed || speech.muted)) halt();
  }, [loop, speech.allowed, speech.muted, halt]);
  function stop() {
    setLoop(false);
    setReview(undefined);
    halt();
  }
  function heard(text: string) {
    if (props.busy) return stop();
    if (!loop) return props.dictate([props.text, text].filter(Boolean).join(" "));
    const { read, draft, stop: cancelled } = command(text, props.kind);
    if (cancelled) return stop();
    if (draft && !props.text) {
      stop();
      props.dictate(draft);
      setReview({ inputs: props.inputs, target: props.target, text: draft, fromLoop: true });
      return;
    }
    const responses = { status: props.status, "read decision": props.decision, "read reply": reply };
    const response = read ? responses[read] : "Please repeat or edit on screen.";
    speech.read(response || "Nothing available to read.", speech.dictate);
  }
  useLayoutEffect(() => {
    const hide = () => { if (document.hidden) close(); };
    document.addEventListener("visibilitychange", hide);
    window.addEventListener("pagehide", close);
    window.addEventListener("offline", close);
    return () => {
      document.removeEventListener("visibilitychange", hide);
      window.removeEventListener("pagehide", close);
      window.removeEventListener("offline", close);
    };
  }, [close]);
  useLayoutEffect(() => {
    if (props.busy) halt();
  }, [props.busy, halt]);
  const announcements = useAnnouncements(speech, props, reply, handsFree);
  if (review) {
    const confirm = () => {
      if (review.fromLoop) announcements.setAutomatic(true);
      props.confirm();
    };
    return <Review props={{ ...props, confirm }} speech={speech} cancel={stop} />;
  }
  return (
    <>
      {props.dictated && <Button variant="primary" disabled={props.disabled} onClick={() => { stop(); setReview({ inputs: props.inputs, target: props.target, text: props.text }); }}>
        Review {props.kind}
      </Button>}
      <SpeechControls speech={{ ...speech, dictate: () => { setLoop(false); speech.dictate(); } }}
        text={reply || props.decision || ""} busy={props.busy} handsFree={handsFree} options={<>
        {props.kind === "message" && provider.playback && <label className="speech__consent">
          <input type="checkbox" checked={full} onChange={e => setFull(e.target.checked)} />Full replies instead of the first sentence
        </label>}
        {announcements.controls}
      </>}>
        <HandsFree speech={speech} busy={props.busy} kind={props.kind} handsFree={handsFree} stop={stop}
          start={() => { setLoop(true); speech.dictate(); }} />
        {props.decision && provider.playback &&
          <Button disabled={speech.muted} onClick={() => { stop(); speech.read(props.decision!); }}>Read decision</Button>}
      </SpeechControls>
    </>
  );
}

export function ConversationSpeech(props: Props) {
  const [open, setOpen] = useState(false);
  const close = useCallback(() => setOpen(false), []);
  return (
    <div className="voice">
      <Button aria-expanded={open} onClick={() => setOpen(!open)}>{open ? "Close speech" : "Speech"}</Button>
      {!open && props.dictated && <span> Open speech to review your {props.kind}.</span>}
      {open && <Panel props={props} close={close} />}
    </div>
  );
}

function HandsFree({ speech, busy, kind, handsFree, stop, start }: {
  speech: Speech; busy: boolean; kind: string; handsFree: boolean; stop: () => void; start: () => void;
}) {
  if (!speech.provider.dictation || !speech.provider.playback) return null;
  return <>
    <p>Say “{kind === "message" ? "status”, “read reply" : "read decision"}” or “cancel”.
      With an empty draft, say “{kind} …” and confirm on screen.{kind === "message" && " This enables automatic replies aloud."}</p>
    <div className="speech__actions">
      <Button disabled={!speech.allowed || speech.muted || busy}
        onClick={start}>
        {handsFree && speech.reading ? "Interrupt and listen" : "Hands-free"}
      </Button>
      {handsFree && <Button variant="danger" onClick={stop}>Stop hands-free</Button>}
    </div>
  </>;
}
