import { Link } from "@slop-factory/router";
import { validId } from "./routes";
import { TicketLink } from "./work";

export function chatLink(href: string) {
  const match = /^(ticket|status|review|question):([0-9]+)$/.exec(href);
  if (!match || !validId(match[2])) return null;
  const [, kind, id] = match;
  if (kind === "question") {
    return <Link to="/" search={{ view: "attention", item: "ask-" + id }}>Question #{id}</Link>;
  }
  const part = kind === "ticket" ? undefined : kind;
  return <TicketLink id={id} part={part}>{part === "status" ? " Progress" : part ? " Reviews" : " Ticket"}</TicketLink>;
}
