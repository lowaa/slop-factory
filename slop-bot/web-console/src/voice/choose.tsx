import { useId, type ReactNode } from "react";
import "./choose.scss";

export function Choose<K extends string>({ label, value, names, order, change, hint }: {
  label: string; value: K; names: Record<K, string>; order: readonly K[]; change: (value: K) => void; hint?: ReactNode;
}) {
  const id = useId();
  return (
    <div className="voice-setting">
      <label htmlFor={id}>{label}</label>
      <select id={id} value={value} aria-describedby={hint ? id + "hint" : undefined} onChange={event => {
        const chosen = order.find(one => one === event.target.value);
        if (chosen !== undefined) change(chosen);
      }}>
        {order.map(one => <option key={one} value={one}>{names[one]}</option>)}
      </select>
      {hint && <small id={id + "hint"}>{hint}</small>}
    </div>
  );
}
