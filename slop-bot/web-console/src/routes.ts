import { optionalOneOf, optionalString, useSearch } from "@slop-factory/router";
import { createBreakpoints } from "@slop-factory/ui/styles";
import { Bell, Bot, Eye, History, Layers, LayoutDashboard, MessagesSquare, Mic, Settings, Wrench } from "lucide-react";

export const screens = createBreakpoints({ mobile: 959 });

export const sections = [
  { id: "chat", label: "Conversations", title: "Global chat", icon: MessagesSquare },
  { id: "voice", label: "Voice", title: "Voice", icon: Mic },
  { id: "dashboard", label: "Dashboard", title: "Dashboard", icon: LayoutDashboard },
  { id: "attention", label: "Attention", title: "Attention", icon: Bell },
  { id: "work", label: "Work", title: "Work", icon: Layers },
  { id: "watch", label: "Watch", title: "Watch", icon: Eye },
  { id: "agents", label: "Agents", title: "Agents", icon: Bot },
  { id: "debt", label: "Debt", title: "Technical debt", icon: Wrench },
  { id: "history", label: "History", title: "History", icon: History },
  { id: "settings", label: "Settings", title: "Settings", icon: Settings },
] as const;

export type Section = typeof sections[number]["id"];

export function validId(value: string) {
  return /^[1-9]\d{0,18}$/.test(value) && BigInt(value) <= 9223372036854775807n;
}

function panelOf(view: Section, search: Record<string, unknown>) {
  if (view === "chat") return optionalOneOf(search, "panel", ["new", "history", "answer"]);
  if (view === "settings") return optionalOneOf(search, "panel", ["voice"]);
  return view === "voice" ? optionalOneOf(search, "panel", ["new", "history", "settings", "check"]) : undefined;
}

export function useRoute() {
  const search = useSearch({ strict: false });
  const section = sections.find(item => item.id === optionalString(search, "view")) ?? sections[0];
  const view = section.id;
  const chat = view === "chat" || view === "voice" ? optionalString(search, "chat") : undefined;
  const panel = panelOf(view, search);
  const ticket = view === "settings" || view === "watch" ? undefined : optionalString(search, "ticket");
  const menu = optionalOneOf(search, "menu", ["open"]) === "open";
  const repo = optionalString(search, "repo");
  const status = optionalString(search, "status");
  const agent = view === "watch" ? optionalString(search, "agent") : undefined;
  const part = ticket ? optionalOneOf(search, "part", ["status", "review"]) : undefined;
  const ask = view === "chat" ? optionalString(search, "ask") : undefined;
  const subject = ask ? optionalString(search, "subject") : undefined;
  const title = view === "chat" && (chat || panel || ask) ? "Conversations" : panel === "voice" ? "Slop Voice" : section.title;
  return { section, title, ticket, part, menu, scope: { ask, subject, view, repo, status, agent, chat, panel, item: optionalString(search, "item") } };
}
