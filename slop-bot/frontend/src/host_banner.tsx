import type { Host } from "../../webapi/gen/slopbot/web/v1/web_pb";
import { When } from "./work";
import "./host_banner.scss";

const doing: Record<string, string> = {
  in_turn: "in a turn",
  starting: "starting",
  attached: "attached to a person",
  person_in_session: "with a person in the session",
  ending: "ending",
  pausing: "pausing",
};

const meaning: Record<string, string> = {
  cordoned: "No new tickets start. The agents it has carry on.",
  draining: "No turns start, and each agent pauses when its turn ends.",
  drained: "Nothing is running. It is safe to switch off.",
};

// HostBanner says the user has taken this host out of service, wherever they
// are in the app: nothing else on the page explains why no work starts.
export function HostBanner({ host }: { host: Host }) {
  return (
    <section className="host-banner" aria-label="Host out of service">
      <p><strong>Host {host.state}</strong> since <When at={host.since} />. {meaning[host.state]}</p>
      {host.left.length > 0 && (
        <>
          <p>
            Waiting for {host.left.length} of {String(host.agents)} agents
            {host.deadline && <>; turns are cut short at <When at={host.deadline} /></>}:
          </p>
          <ul>
            {host.left.map(a => (
              <li key={a.ticket}>#{a.ticket} {a.agent} · {doing[a.doing] ?? a.doing}</li>
            ))}
          </ul>
        </>
      )}
      <p>To put it back in service, run <code>slop-bot uncordon</code>.</p>
    </section>
  );
}
