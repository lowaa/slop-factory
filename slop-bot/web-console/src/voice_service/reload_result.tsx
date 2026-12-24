import { ProfileChange, type AppliedProfile, type ConfigurationProblem, type ReloadResult } from "@slop-factory/voice/admin";
import { kindName, reasonWords } from "./words";

function applied({ change, profile, reason }: AppliedProfile) {
  switch (change) {
    case ProfileChange.OFF: return "off";
    case ProfileChange.LOADED: return `now ${profile}`;
    case ProfileChange.KEPT: return `unchanged, ${profile}${reason && ` (not ready: ${reasonWords(reason)})`}`;
    default: return profile;
  }
}

export function Reloaded({ result: { profiles, needsRestart } }: { result: ReloadResult }) {
  return (
    <>
      <ul>{profiles.map(p => <li key={`${p.kind} ${p.profile}`}><strong>{kindName(p.kind)}:</strong> {applied(p)}</li>)}</ul>
      <NeedsRestart settings={needsRestart} />
    </>
  );
}

export function NeedsRestart({ settings }: { settings: string[] }) {
  if (!settings.length) return null;
  return <p>Changed, and needs <code>slop-voice service restart</code>: {settings.join(", ")}.</p>;
}

export function Problems({ problems }: { problems: ConfigurationProblem[] }) {
  return (
    <>
      <ul>
        {problems.map(({ setting, line }) => (
          <li key={`${setting} ${line}`}>
            {setting ? <code>{setting}</code> : line ? "A setting" : "The file is missing, or can’t be read"}{line ? `, line ${line}` : ""}
          </li>
        ))}
      </ul>
      <p>Run <code>slop-voice config check</code> on Slop Voice’s machine to see what is wrong. It isn’t sent here, as it can quote a key.</p>
    </>
  );
}
