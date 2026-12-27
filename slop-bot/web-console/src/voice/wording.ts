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

// What a chat is called until it is named after what it is about.
export const newChat = "New chat";

// madeAt is when a chat was made, as somebody may say it.
export function madeAt({ created }: Pick<ChatState, "created">) {
  return created ? new Date(created).toLocaleString(undefined, { day: "numeric", month: "long", hour: "numeric", minute: "2-digit" }) : "";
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

// here: it is the chat that is open. shared: another has that name too.
export function newName(chat: Pick<ChatState, "title">, name: string, { here, shared }: { here: boolean; shared: boolean }) {
  return `${here ? "This chat" : clip(chat.title)} is now called ${clip(name).replace(/[.!?]+$/, "")}.` + (shared ? " Another conversation is called that too." : "");
}

export const haveMoved = (text: string) => `You said “${text}” and have moved since, so nothing was done.`;

// notDone is what the page says of a command that it gave up. moved: the user went
// to another chat before it was done.
export const notDone = (text: string, moved: boolean) => moved ? haveMoved(text) : `“${text.trim().replace(/[.!?]+$/, "")}” wasn’t done.`;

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

// Slop Voice keeps whole sentences of an announcement up to 200 bytes, so a
// longer one is said in parts. A little less, as it may end a part with a stop.
const mostSaidAtOnce = 190;
const encoder = new TextEncoder();
const size = (text: string) => encoder.encode(text).length;

// inParts cuts text into parts that are each said whole, at the ends of
// sentences where it can and of words where it can't.
export function inParts(text: string, most = mostSaidAtOnce): string[] {
  const pieces = text.trim().split(/(?<=[.!?])\s+/).flatMap(sentence => size(sentence) <= most ? [sentence] : sentence.split(/\s+/).flatMap(word => cut(word, most)));
  const parts: string[] = [];
  for (const piece of pieces) {
    const joined = parts.length ? parts.at(-1) + " " + piece : piece;
    if (parts.length && size(joined) <= most) parts[parts.length - 1] = joined;
    else parts.push(piece);
  }
  return parts;
}

// cut is for a word too long for one part, which nobody says.
function cut(word: string, most: number): string[] {
  const parts = [""];
  for (const char of word) {
    if (size(parts.at(-1)! + char) > most) parts.push("");
    parts[parts.length - 1] += char;
  }
  return parts;
}

// What is said while there is no answer yet, in turn. Nothing in them may sound
// like "stop", or the user's own "stop" over them would be taken for an echo.
const firstWords = ["Working on it.", "Okay, looking into it.", "I’m on it.", "Okay, one moment."];
const moreWords = ["Still working on it.", "This is taking a while. I’m still on it."];
const queuedWords = { first: ["That’s next in line."], more: ["That’s still waiting in line."] };

// fillers gives one of them. turn: any number, and the next one gives another.
export function fillers({ queued, first, turn }: { queued: boolean; first: boolean; turn: number }) {
  const all = queued ? queuedWords[first ? "first" : "more"] : first ? firstWords : moreWords;
  return all[turn % all.length];
}

export const allFillers = [...firstWords, ...moreWords, ...queuedWords.first, ...queuedWords.more];
