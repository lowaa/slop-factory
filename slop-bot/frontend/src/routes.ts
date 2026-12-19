import { optionalOneOf, optionalString, useSearch } from "@slop-factory/router";
import { createBreakpoints } from "@slop-factory/ui/styles";
import { Bell, Bot, History, Layers, LayoutDashboard, MessagesSquare, Settings, Wrench } from "lucide-react";

export const screens = createBreakpoints({ mobile: 959 });

export const sections = [
  { id: "chat", label: "Conversations", title: "Global chat", icon: MessagesSquare },
  { id: "dashboard", label: "Dashboard", title: "Dashboard", icon: LayoutDashboard },
  { id: "attention", label: "Attention", title: "Attention", icon: Bell },
  { id: "work", label: "Work", title: "Work", icon: Layers },
  { id: "agents", label: "Agents", title: "Agents", icon: Bot },
  { id: "debt", label: "Debt", title: "Technical debt", icon: Wrench },
  { id: "history", label: "History", title: "History", icon: History },
  { id: "settings", label: "Settings", title: "Settings", icon: Settings },
] as const;

export type Section = typeof sections[number]["id"];

export function useRoute() {
  const search = useSearch({ strict: false });
  const section = sections.find(item => item.id === optionalString(search, "view")) ?? sections[0];
  const view = section.id;
  const ticket = view === "chat" || view === "settings" ? undefined : optionalString(search, "ticket");
  const menu = optionalOneOf(search, "menu", ["open"]) === "open";
  const repo = optionalString(search, "repo");
  const status = optionalString(search, "status");
  return { section, ticket, menu, scope: { view, repo, status } };
}
