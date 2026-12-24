import { Link } from "@slop-factory/router";
import Button from "@slop-factory/ui/button";
import { ArrowRight, CircleAlert, RotateCw } from "lucide-react";
import type { Connection } from "./model";
import { sections } from "./routes";
import "./empty.scss";

const empty = {
  voice: ["No conversations yet", "Start one in Conversations, then talk to it here."],
  dashboard: ["No work yet", "Workspace activity will appear here."],
  watch: ["No active workers", "Live workers appear here."],
  agents: ["No agents", "No active or waiting agents."],
  debt: ["No open debt", "Debt will appear here."],
  chat: ["Start a conversation", "Messages in global chat will appear here."],
  work: ["No tickets yet", "Tickets will appear here when work is assigned."],
  attention: ["You’re all caught up", "Questions and decisions that need you will appear here."],
  history: ["No history yet", "Past conversations will appear here."],
};

// A sleeping version of the bot in the navigation.
function SleepingBot() {
  return (
    <svg className="bot" aria-hidden viewBox="0 0 200 128" fill="none" stroke="currentColor" strokeWidth="3"
      strokeLinecap="round" strokeLinejoin="round">
      <ellipse cx="100" cy="113" rx="55" ry="5" fill="var(--color-accent-dim)" stroke="none" />
      <g transform="rotate(-6 100 78)">
        <path d="M100 46V30" />
        <circle cx="100" cy="26" r="5" fill="var(--color-accent)" />
        <rect x="47" y="66" width="106" height="25" rx="8" fill="var(--color-accent-dim)" />
        <rect x="56" y="45" width="88" height="62" rx="21" fill="var(--color-bg-raised)" />
        <rect x="65" y="54" width="70" height="43" rx="15" fill="var(--color-accent-dim)" stroke="none" />
        <path d="M78 75q5 6 11 0m22 0q5 6 11 0m-25 10h6" />
      </g>
      <path d="M140 29h8l-8 9h8m9-28h13l-13 14h13" />
      <path d="M31 40v12m-6-6h12m132 35v8m-4-4h8" strokeWidth="2" />
    </svg>
  );
}

export function Empty({ connection, section }: {
  connection: Connection;
  section: typeof sections[number];
}) {
  const { state } = connection;
  if (state === "pending") return <output className="empty">Loading workspace…</output>;
  const error = state === "error";
  const [title, description] = state === "connected" && section.id !== "settings"
    ? empty[section.id]
    : error
      ? ["Couldn’t load this view", "Check the Slop-bot service and try again."]
      : ["Slop-bot is disconnected", `Connect to the Slop-bot service to see ${section.title.toLowerCase()}.`];
  const Icon = error ? CircleAlert : section.icon;
  return (
    <div className="empty">
      {state === "disconnected" ? <SleepingBot /> : <Icon aria-hidden size={38} />}
      <div role={error ? "alert" : "status"}>
        <h2>{title}</h2>
        <p>{description}</p>
      </div>
      {state !== "connected" && (connection.retry ? (
        <Button variant="primary" onClick={connection.retry}><RotateCw aria-hidden size={16} />Try again</Button>
      ) : (
        <Link to="/" search={{ view: "settings" }}>
          Connection details <ArrowRight aria-hidden size={16} />
        </Link>
      ))}
    </div>
  );
}
