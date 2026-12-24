import { useId, type ReactNode } from "react";
import type { UseQueryResult } from "@tanstack/react-query";
import { Code, ConnectError } from "@connectrpc/connect";
import { away } from "./admin";
import { callProblem } from "./words";

interface Props<T> {
  title: string;
  query: Pick<UseQueryResult<T>, "data" | "error">;
  // Instead of the usual words for an error.
  explained?: ReactNode;
  children: (data: T) => ReactNode;
}

// Part is one piece of the page, which loads, fails and grows old by itself.
export function Part<T>({ title, query: { data, error }, explained, children }: Props<T>) {
  const heading = useId();
  // This Slop Voice is older than the page. The rest of it works.
  if (error && ConnectError.from(error).code === Code.Unimplemented) return null;
  return (
    <section aria-labelledby={heading}>
      <h2 id={heading}>{title}</h2>
      {!!error && (explained ?? <p role="alert">{away(error) ? `Can’t reach Slop Voice.${data === undefined ? "" : " What is below may be old."} Trying again…` : callProblem(error)}</p>)}
      {data === undefined ? !error && <output>Loading…</output> : children(data)}
    </section>
  );
}
