import type { useAppearance } from "./theme";
import { Monitor, Moon, Sun } from "lucide-react";
import "./appearance.scss";

const options = [
  { name: "System", value: "system", icon: Monitor },
  { name: "Light", value: "light", icon: Sun },
  { name: "Dark", value: "dark", icon: Moon },
] as const;

export function Appearance({ value, select }: ReturnType<typeof useAppearance>) {
  return (
    <fieldset className="appearance">
      <legend>Appearance</legend>
      {options.map(({ name, value: choice, icon: Icon }) => (
        <label key={choice}>
          <input type="radio" name="theme" checked={value === choice} onChange={() => select(choice)} />
          <Icon aria-hidden size={20} />
          {name}
        </label>
      ))}
    </fieldset>
  );
}
