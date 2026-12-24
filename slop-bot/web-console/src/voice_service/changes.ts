import { equals } from "@bufbuild/protobuf";
import { type Configuration, type KindSettings, type Profile, ProfileSchema } from "@slop-factory/voice/admin";
import { defaultsFromWire } from "@slop-factory/voice";
import { kindName } from "./words";

const used = ({ selected, offered }: KindSettings) => [selected, ...offered].filter(Boolean);

function kindChanges(before: KindSettings | undefined, after: KindSettings) {
  const name = kindName(after.kind);
  const changes: string[] = [];
  if (before?.selected !== after.selected) changes.push(`${name}: ${before?.selected || "off"} → ${after.selected || "off"}`);
  if (before?.offered.join() !== after.offered.join()) changes.push(`${name}, offered: ${after.offered.join(", ") || "none"}`);
  const old = new Map(before?.profiles.map(p => [p.name, p]));
  for (const p of after.profiles) {
    const was = old.get(p.name);
    if (!was) changes.push(`${name}: new profile ${p.name}`);
    else if (!equals(ProfileSchema, was, p)) changes.push(`${name}: ${p.name} changed`);
    old.delete(p.name);
  }
  for (const gone of old.keys()) changes.push(`${name}: ${gone} removed`);
  return changes;
}

// changesOf is what can be told here of how the file differs from what runs.
export function changesOf(before: Configuration, after: Configuration) {
  const changes = after.kinds.flatMap(kind => kindChanges(before.kinds.find(k => k.kind === kind.kind), kind));
  if (before.localOnly !== after.localOnly) changes.push(after.localOnly ? "Local only: turned on" : "Local only: turned off");
  if (before.vocabularyCount !== after.vocabularyCount) changes.push(`Names and terms: ${before.vocabularyCount} → ${after.vocabularyCount}`);
  if (JSON.stringify(defaultsFromWire(before.defaults)) !== JSON.stringify(defaultsFromWire(after.defaults))) changes.push("Voice defaults changed");
  return changes;
}

// leaving is the profiles in use that send data to another machine.
export function leaving({ kinds }: Configuration): { kind: string; profile: Profile }[] {
  return kinds.flatMap(settings => settings.profiles
    .filter(({ name, destination }) => destination?.offHost && used(settings).includes(name))
    .map(profile => ({ kind: settings.kind, profile })));
}
