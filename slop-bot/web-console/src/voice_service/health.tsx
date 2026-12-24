import { useQuery } from "@tanstack/react-query";
import { componentFromWire } from "@slop-factory/voice";
import type { ProviderHealth } from "@slop-factory/voice/admin";
import type { VoiceAdmin } from "./admin";
import { Part } from "./part";
import { parts } from "./use_service";
import { kindName, reasonWords } from "./words";

const states = { ready: "Ready", loading: "Loading", failed: "Not working", unconfigured: "Off" };

export function Health({ admin }: { admin: VoiceAdmin }) {
  return (
    <Part title="Health" query={useQuery(parts(admin).health)}>
      {({ ready, providers }) => (
        <>
          <p><strong>{ready ? "Voice can be used." : "Voice can’t be used."}</strong></p>
          <ul className="service-list">{providers.map(p => <Provider key={`${p.component?.kind} ${p.profile}`} provider={p} />)}</ul>
        </>
      )}
    </Part>
  );
}

function Provider({ provider: { component, profile, selected } }: { provider: ProviderHealth }) {
  if (!component) return null;
  const { kind, state, reason } = componentFromWire(component);
  return (
    <li className="service-line">
      <span><strong>{kindName(kind)}</strong>{profile && ` ${profile}`}{profile && !selected && <small> offered</small>}</span>
      <span className="service-state" data-state={state}>{states[state]}{state === "failed" && `: ${reasonWords(reason)}`}</span>
    </li>
  );
}
