import { useCallback, useState } from "react";
import { useQuery } from "@tanstack/react-query";
import Button from "@slop-factory/ui/button";
import { client } from "./queries";
import { TerminalDialog, type Mode } from "./terminal_dialog";

interface Availability {
  holder: string;
  state: string;
  mode: string;
}

export function ControlOffer({ info, attach, reconnect }: {
  info: Availability; attach: (mode: Mode) => void; reconnect: boolean;
}) {
  const { holder, mode } = info;
  if (holder) {
    const owner = holder === "cli" ? "CLI" : "Another browser tab";
    return <span>{owner} · {info.state === "attached" ? "in control" : "handover pending"}</span>;
  }
  if (mode !== "join" && mode !== "handover") return <span>Terminal unavailable for this worker or driver</span>;
  return (
    <>
      <span>{mode === "join" ? "Join the running terminal" : "Handover waits for the turn to finish"}</span>
      <Button variant="tonal" onClick={() => attach(mode)}>
        {reconnect ? "Reconnect" : mode === "join" ? "Join live" : "Take control"}
      </Button>
    </>
  );
}

export function WorkerControl({ agent }: { agent: string }) {
  const [mode, attach] = useState<Mode>();
  const [notice, setNotice] = useState("");
  const finish = useCallback((message: string) => {
    setNotice(message);
    attach(undefined);
  }, []);
  return (
    <div className="worker-control">
      {notice && <output>{notice}</output>}
      {mode ? <TerminalDialog agent={agent} mode={mode} finish={finish} />
        : <Lookup agent={agent} attach={attach} reconnect={!!notice} />}
    </div>
  );
}

function Lookup({ agent, attach, reconnect }: {
  agent: string; attach: (mode: Mode) => void; reconnect: boolean;
}) {
  const info = useQuery({
    queryKey: ["terminal", agent], gcTime: 0,
    queryFn: ({ signal }) => client.getTerminal({ agent }, { signal, timeoutMs: 10000 }),
    refetchInterval: 3000, refetchOnWindowFocus: true,
  });
  if (info.isError) return <Button onClick={() => void info.refetch()}>Recheck terminal</Button>;
  if (!info.data) return <span>Checking terminal…</span>;
  return <ControlOffer info={info.data} attach={attach} reconnect={reconnect} />;
}
