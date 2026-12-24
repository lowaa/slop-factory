import { useEffect, useEffectEvent, useRef, useState, type ButtonHTMLAttributes, type KeyboardEvent, type PointerEvent } from "react";
import "./hold_button.scss";

export interface HoldButtonProps extends Omit<ButtonHTMLAttributes<HTMLButtonElement>,
  "type" | "onPointerDown" | "onPointerMove" | "onPointerUp" | "onPointerCancel" | "onLostPointerCapture" | "onKeyDown" | "onKeyUp" | "onBlur" | "onContextMenu"> {
  onPress: () => void;
  // Let go on the button.
  onRelease: () => void;
  // Let go in any other way: sliding off, Escape, a phone call, the page
  // being hidden, or the button being disabled or removed.
  onCancel: () => void;
}

// A thumb rolls a little while it holds on.
const SLACK_PX = 24;

function isOn(button: Element, { clientX, clientY }: PointerEvent) {
  const { left, right, top, bottom } = button.getBoundingClientRect();
  return clientX >= left - SLACK_PX && clientX <= right + SLACK_PX && clientY >= top - SLACK_PX && clientY <= bottom + SLACK_PX;
}

// Each onPress is followed by exactly one onRelease or onCancel.
export default function HoldButton({ onPress, onRelease, onCancel, className, disabled, ...rest }: HoldButtonProps) {
  // What holds it: a pointer's id, or a key.
  const holder = useRef<number | string | undefined>(undefined);
  const [held, setHeld] = useState(false);

  function press(by: number | string) {
    if (holder.current !== undefined) return;
    holder.current = by;
    setHeld(true);
    onPress();
  }

  function end(how: () => void, by = holder.current) {
    if (holder.current === undefined || by !== holder.current) return;
    holder.current = undefined;
    setHeld(false);
    how();
  }

  const cancel = useEffectEvent(() => end(onCancel));
  const removed = useEffectEvent(() => {
    if (holder.current === undefined) return;
    holder.current = undefined;
    onCancel();
  });

  useEffect(() => {
    if (!held) return undefined;
    const hidden = () => { if (document.visibilityState === "hidden") cancel(); };
    const left = () => cancel();
    window.addEventListener("blur", left);
    window.addEventListener("pagehide", left);
    document.addEventListener("visibilitychange", hidden);
    return () => {
      window.removeEventListener("blur", left);
      window.removeEventListener("pagehide", left);
      document.removeEventListener("visibilitychange", hidden);
    };
  }, [held]);
  // A disabled button gets no more events, so nothing else would end it.
  useEffect(() => { if (disabled) cancel(); }, [disabled]);
  useEffect(() => () => removed(), []);

  function pointerDown(event: PointerEvent<HTMLButtonElement>) {
    if (event.button !== 0 || !event.isPrimary) return;
    event.currentTarget.setPointerCapture(event.pointerId);
    press(event.pointerId);
  }

  function keyDown(event: KeyboardEvent) {
    if (event.key === "Escape" && holder.current !== undefined) {
      event.preventDefault();
      end(onCancel);
    }
    if (event.key !== " " && event.key !== "Enter") return;
    event.preventDefault();
    if (!event.repeat) press(event.key);
  }

  return (
    <button {...rest} type="button" disabled={disabled} data-held={held} className={["hold-button", className].filter(Boolean).join(" ")}
      onPointerDown={pointerDown}
      onPointerMove={event => { if (!isOn(event.currentTarget, event)) end(onCancel, event.pointerId); }}
      onPointerUp={event => end(isOn(event.currentTarget, event) ? onRelease : onCancel, event.pointerId)}
      onPointerCancel={event => end(onCancel, event.pointerId)}
      onLostPointerCapture={event => end(onCancel, event.pointerId)}
      onKeyDown={keyDown}
      onKeyUp={event => end(onRelease, event.key)}
      onBlur={() => end(onCancel)}
      // A long press on a phone would open a menu, which ends the hold.
      onContextMenu={event => event.preventDefault()}
    />
  );
}
