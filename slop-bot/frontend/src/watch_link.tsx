import { Link } from "@slop-factory/router";
import type { ReactNode } from "react";

export function WatchLink({ agent, children }: { agent: string; children?: ReactNode }) {
  return <Link to="/" search={{ view: "watch", agent }}>{children ?? `Watch ${agent}`}</Link>;
}
