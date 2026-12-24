import type { Timestamp } from "@bufbuild/protobuf/wkt";
import { timestampDate } from "@bufbuild/protobuf/wkt";
import type { Principal } from "./api";

// A time as a message has it, or as JSON does.
export function dateOf(at?: Timestamp | string): Date | undefined {
  if (!at) return undefined;
  const date = typeof at === "string" ? new Date(at) : timestampDate(at);
  return Number.isNaN(date.getTime()) ? undefined : date;
}

export function timeAgo(at?: Timestamp): string {
  const date = dateOf(at);
  if (!date) return "";
  const then = date.getTime();
  const seconds = Math.round((Date.now() - then) / 1000);
  if (seconds < 0) return "just now";
  if (seconds < 60) return "just now";
  const minutes = Math.round(seconds / 60);
  if (minutes < 60) return `${minutes}m ago`;
  const hours = Math.round(minutes / 60);
  if (hours < 24) return `${hours}h ago`;
  const days = Math.round(hours / 24);
  if (days < 30) return `${days}d ago`;
  return new Date(then).toLocaleDateString();
}

export function formatDateTime(at?: Timestamp | string): string {
  const date = dateOf(at);
  if (!date) return "";
  return date.toLocaleString(undefined, {
    year: "numeric",
    month: "short",
    day: "numeric",
    hour: "2-digit",
    minute: "2-digit",
  });
}

// The daemon runs for one person, so a "user" principal is "you".
export function principalLabel(principal?: Principal): string {
  if (!principal) return "";
  if (principal.kind === "agent") return principal.agent || "agent";
  if (principal.kind === "user") return "you";
  return principal.kind || "";
}

export function repoLabel(repo?: string): string {
  if (!repo) return "";
  return repo.split("/").pop() || repo;
}