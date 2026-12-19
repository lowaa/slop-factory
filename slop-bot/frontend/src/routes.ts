import { optionalOneOf, optionalString, useSearch } from "@slop-factory/router";
import { createBreakpoints } from "@slop-factory/ui/styles";
import { Bell, Eye, History, Layers, MessagesSquare, Settings } from "lucide-react";

export const screens = createBreakpoints({ mobile: 959 });

export const sections = [
  { id: "chat", label: "Conversations", title: "Global chat", icon: MessagesSquare },
  { id: "work", label: "Work", title: "Work", icon: Layers },
  { id: "watch", label: "Watch", title: "Watch", icon: Eye },
  { id: "attention", label: "Attention", title: "Attention", icon: Bell },
  { id: "history", label: "History", title: "History", icon: History },
  { id: "settings", label: "Settings", title: "Settings", icon: Settings },
] as const;

export type Section = typeof sections[number]["id"];

export function useRoute() {
  const search = useSearch({ strict: false });
  const section = sections.find(item => item.id === optionalString(search, "view")) ?? sections[0];
  const ticket = section.id === "work" ? optionalString(search, "ticket") : undefined;
  const menu = optionalOneOf(search, "menu", ["open"]) === "open";
  const agent = section.id === "watch" ? optionalString(search, "agent") : undefined;
  return { section, ticket, agent, menu };
}
