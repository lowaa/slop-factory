import { useSyncExternalStore, type ReactNode } from "react";
import { useQuery } from "@tanstack/react-query";
import { Link } from "@slop-factory/router";
import Button from "@slop-factory/ui/button";
import { ArrowLeft, Lock } from "lucide-react";
import type { Standing, VoiceAdmin } from "./admin";
import { Configuration } from "./configuration";
import { Hardware } from "./hardware";
import { Health } from "./health";
import { JobBar, RecentJobs } from "./jobs";
import { KeyForm } from "./key_form";
import { Models } from "./models";
import { useCheck, useJobs, useWork } from "./use_service";
import "./service_page.scss";

export function ServicePage({ admin }: { admin?: VoiceAdmin }) {
  return (
    <div className="voice-service">
      <Link className="voice-link" to="/" search={{ view: "settings" }}><ArrowLeft aria-hidden size={17} />Back to settings</Link>
      {admin ? <Service admin={admin} /> : <p>Voice isn’t set up for the address you opened Console at, so there is no Slop Voice to look after.</p>}
    </div>
  );
}

function Service({ admin }: { admin: VoiceAdmin }) {
  const standing = useSyncExternalStore(admin.standing.subscribe, admin.standing.snapshot);
  const settled = standing === "open" || standing === "locked" || standing === "refused";
  useQuery({
    queryKey: ["voice-service-standing"], gcTime: 0, enabled: !settled, refetchInterval: admin.pace.rest,
    queryFn: async () => { await admin.look(); return null; },
  });
  if (standing === "open") return <Open admin={admin} />;
  if (settled) return <KeyForm admin={admin} refused={standing === "refused"} />;
  return unavailable[standing];
}

const unavailable: Record<Exclude<Standing, "open" | "locked" | "refused">, ReactNode> = {
  asking: <output>Asking Slop Voice…</output>,
  off: (
    <section>
      <h2>Administration is off</h2>
      <p>To look after Slop Voice from here, make an admin key on the machine it runs on:</p>
      <pre><code>(umask 077 && openssl rand -hex 32 &gt; ~/.config/slop-voice/admin-secret)</code></pre>
      <p>Name it in Slop Voice’s configuration, then run <code>slop-voice service restart</code>:</p>
      <pre><code>admin_secret_file: admin-secret</code></pre>
      <p>Until then, use the <code>slop-voice</code> command there.</p>
    </section>
  ),
  old: (
    <section>
      <h2>This Slop Voice can’t be looked after from here</h2>
      <p>It is from before Console could do that. Upgrade it, or use the <code>slop-voice</code> command on its machine.</p>
    </section>
  ),
  insecure: (
    <section>
      <h2>Not over this connection</h2>
      <p>The admin key is only for HTTPS, or for a browser on Slop Voice’s own machine. Open Console at its HTTPS address.</p>
    </section>
  ),
  unreachable: (
    <section role="alert">
      <h2>Can’t reach Slop Voice</h2>
      <p>It may be down, or not allow this address. This page keeps trying.</p>
    </section>
  ),
};

function Open({ admin }: { admin: VoiceAdmin }) {
  const jobs = useJobs(admin);
  const work = useWork(admin);
  const check = useCheck(admin);
  return (
    <>
      <div className="service-top">
        <p>What Slop Voice runs with, and the models on its machine.</p>
        <Button onClick={() => admin.lock()}><Lock aria-hidden size={16} />Forget the key</Button>
      </div>
      <Health admin={admin} />
      <Configuration admin={admin} work={work} check={check} jobs={jobs ?? []} />
      <Models admin={admin} work={work} check={check} jobs={jobs ?? []} />
      <Hardware admin={admin} />
      <RecentJobs jobs={jobs} />
      <JobBar admin={admin} work={work} jobs={jobs ?? []} />
    </>
  );
}
