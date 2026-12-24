import { useQuery } from "@tanstack/react-query";
import type { GraphicsCard } from "@slop-factory/voice/admin";
import type { VoiceAdmin } from "./admin";
import { Part } from "./part";
import { parts } from "./use_service";
import { memory, profileName } from "./words";

export function Hardware({ admin }: { admin: VoiceAdmin }) {
  return (
    <Part title="Graphics cards" query={useQuery(parts(admin).hardware)}>
      {cards => cards.length ? (
        <>
          <ul className="service-list">{cards.map(card => <Card key={card.number} card={card} />)}</ul>
          {!cards.some(card => card.default) && <p>A profile can’t say plain <code>gpu</code> here, as it isn’t clear which card is the largest. Use a number.</p>}
        </>
      ) : <p>There are none. Models run on the CPU.</p>}
    </Part>
  );
}

function Card({ card }: { card: GraphicsCard }) {
  const { number, vendor, pciId, memoryBytes: total, memoryUsedBytes: used, usedBy } = card;
  return (
    <li>
      <h3>{vendor || "Graphics card"} <code>gpu:{number}</code></h3>
      <small>{pciId}{card.default && " · plain gpu means this one"}</small>
      {total === undefined ? <p>Its driver doesn’t say how much memory it has.</p> : used === undefined ? <p>{memory(total)} of memory</p> : (
        <label>{memory(used)} of {memory(total)} in use, by all programs<progress max={Number(total)} value={Number(used)} /></label>
      )}
      <p>{usedBy.length ? `Slop Voice runs on it: ${usedBy.map(profileName).join(", ")}` : "Slop Voice runs nothing on it itself."}</p>
    </li>
  );
}
