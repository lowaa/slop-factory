import type { Command, Target } from "./phrases";
import type { ChatState } from "./voice_chat";

// What Console says of a ticket: its title, that there is none, or nothing
// when it couldn't be asked.
export type TicketTitle = { title: string } | "missing" | undefined;

// Slop Voice cuts an announcement at 200 characters, and what is asked comes
// at the end of one.
const nameLength = 60;

export function clip(text: string, most = nameLength) {
  const all = Array.from(text.trim());
  return all.length <= most ? all.join("") : all.slice(0, most - 1).join("").trimEnd() + "…";
}

export function scopeName({ kind, target }: ChatState["scope"]) {
  if (kind === "global") return "Global chat";
  return kind === "ticket" ? "Ticket #" + target : "Repository " + target;
}

// A chat by its name, and by its ticket's if that isn't its name already.
export function chatName(chat: Pick<ChatState, "title" | "scope">, ticket?: TicketTitle) {
  const { kind, target } = chat.scope;
  const title = clip(chat.title);
  if (kind !== "ticket") return title;
  const named = new RegExp(`(?<!\\d)${target}(?!\\d)`).test(title) ? title : `${title}, for ticket ${target}`;
  const about = typeof ticket === "object" ? clip(ticket.title) : "";
  return about && !title.includes(about) ? `${named}, ${about}` : named;
}

export function arrival(chat: ChatState, { created, news, ticket }: { created: boolean; news: boolean; ticket?: TicketTitle }) {
  const name = chatName(chat, ticket);
  if (created) return `New conversation: ${name}.`;
  return `Now in ${name}.` + (chat.working ? " Still working." : news ? " There is something new here." : "");
}

export function targetName(to: Target | undefined) {
  if (to?.kind === "ticket") return "ticket " + to.id;
  return to?.kind === "repository" ? "repository " + clip(to.name) : to ? clip(to.name) : "";
}

export function describe(command: Command) {
  if (command.do === "switch") return "Switch to the conversation " + (command.to.kind === "name" ? "called " : "for ") + targetName(command.to);
  if (command.do !== "create") return "";
  return "Start a new conversation" + (command.for ? " for " + targetName(command.for) : "") + (command.title ? " called " + clip(command.title) : "");
}

export function ticketLine(id: string, ticket: TicketTitle) {
  if (ticket === "missing") return `There is no ticket ${id}.`;
  return ticket ? `Ticket ${id} is ${clip(ticket.title)}.` : "";
}
