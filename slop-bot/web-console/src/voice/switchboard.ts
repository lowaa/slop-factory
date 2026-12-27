import { newRequestId } from "../request_id";
import { named, near, which, type Ask, type Subject } from "./command_question";
import type { ChatName, Utterance } from "./outbox";
import { find, isCalled, isLetter, isSaidIn, parseAnswer, soundsCalled, type Command, type Target } from "./phrases";
import { isSayable } from "./questions";
import { VoiceChatError, type ChatState, type NewChat, type VoiceChat } from "./voice_chat";
import { chatName, clip, madeAt, newChat, newName, scopeName, targetName, type TicketTitle } from "./wording";

// A chat's new name, which can be taken back.
export interface Renamed {
  chat: string;
  was: string;
  name: string;
  // What the page said of it.
  told?: string;
}

export interface SwitchboardPorts {
  chats: VoiceChat;
  // The configured repositories' names.
  repositories: () => Promise<string[]>;
  ticket: (id: string) => Promise<TicketTitle>;
  here: () => ChatState | undefined;
  before: () => ChatName | undefined;
  // The search that is under way, if one is. Without it, nothing comes of what
  // was found.
  job: () => number | undefined;
  // Whether nothing is looked for, nor asked about.
  isFree: () => boolean;
  isHandsFree: () => boolean;
  found: (job: number, problem?: string) => void;
  ask: (said: Utterance, ask: Ask) => void;
  go: (chat: string, made: boolean) => void;
  showList: () => void;
  renamed: (chat: ChatState) => void;
  tell: (text: string) => void;
  // Sends the words to the agent after all.
  send: (said: Utterance) => void;
  changed: () => void;
}

// How many recent chats a name is looked for in.
const searched = 200;
const page = 100;

const failures: Record<VoiceChatError["reason"], string> = {
  invalid: "Slop-bot didn’t accept that name.",
  missing: "That ticket doesn’t exist.",
  busy: "Slop-bot is busy. Try again in a moment.",
  changed: "This conversation’s settings can’t be used for a new one. Choose others under New conversation.",
  conflict: "That conversation was already made with another name.",
  unreachable: "Slop-bot didn’t answer. Check the connection, then try again.",
};

const unnamed: Partial<Record<VoiceChatError["reason"], string>> = {
  invalid: failures.invalid,
  missing: "That conversation isn’t available any more.",
  busy: failures.busy,
};

// What is to be looked for. wanted: a chat that may or may not have been made.
export type Work = { said: Utterance } & ({ command: Command } | { wanted: NewChat });

// Switchboard finds, names and makes chats, for a tap or for something said. What it
// finds only opens another chat: nothing here ends a turn. What is asked about it,
// and what comes of the answer, is in the chart.
export class Switchboard {
  private readonly ports: SwitchboardPorts;
  private last?: Renamed;
  // Nothing has been asked of the agent since the last renaming.
  private justRenamed = false;
  // How often something was asked of the agent.
  private asks = 0;
  // The search that waits for what it looks for, and has done nothing yet.
  private waiting?: number;

  constructor(ports: SwitchboardPorts) {
    this.ports = ports;
  }

  get renamed() {
    return this.last;
  }

  // isLooking reports whether what is under way would come to nothing if it was
  // given up. A chat being named or made tells of itself, whatever comes next.
  get isLooking() {
    return this.waiting !== undefined && this.waiting === this.ports.job();
  }

  // movedOn is for something asked of the agent.
  movedOn() {
    this.asks++;
    this.justRenamed = false;
  }

  // rename gives a chat another name, and says so. It returns what went wrong,
  // if anything did.
  async rename(chat: ChatName, title: string): Promise<string | undefined> {
    const { ports } = this;
    try {
      const now = await ports.chats.rename(chat.id, title);
      const last: Renamed = { chat: chat.id, was: chat.title, name: now.title };
      this.last = last;
      this.justRenamed = true;
      ports.renamed(now);
      const shared = await this.isShared(now);
      // Another name since is the one to speak of.
      if (this.last !== last) return undefined;
      const told = newName(chat, now.title, { here: ports.here()?.id === chat.id, shared });
      this.last = { ...last, told };
      ports.tell(told);
      ports.changed();
      return undefined;
    } catch (error) {
      const reason = error instanceof VoiceChatError ? error.reason : "unreachable";
      return unnamed[reason] ?? "Couldn’t confirm the new name. Check the connection, then try again.";
    }
  }

  // unname gives the chat that was renamed last its old name again.
  async unname() {
    const { last } = this;
    if (last) await this.renameAloud({ id: last.chat, title: last.name }, last.was);
  }

  // seek does what was asked for, for as long as the user waits for it.
  async seek(job: number, work: Work) {
    let problem: string | undefined;
    try {
      await ("command" in work ? this.carryOut(work.command, work.said) : this.request(work.wanted, work.said));
    } catch (error) {
      problem = failures[error instanceof VoiceChatError ? error.reason : "unreachable"];
    }
    this.ports.found(job, problem);
  }

  // askIfCalled asks about a word that may be a chat's name said by itself, and
  // reports whether any chat is called that. It holds nothing else up.
  async askIfCalled(said: Utterance): Promise<boolean> {
    const answer = parseAnswer(said.text);
    const { asks } = this;
    const taken = () => this.asks !== asks || !this.ports.isFree() || this.ports.here()?.id !== said.chat.id;
    if ((answer && answer.is !== "number") || taken()) return false;
    let all: ChatState[];
    try {
      all = await this.recent();
    } catch {
      return false;
    }
    const called = this.others(all.filter(chat => soundsCalled(said.text, chat)));
    if (!called.length || taken()) return false;
    if (called.length === 1) this.confirmName(called[0].title, said);
    else this.ports.ask(said, which(said.text.trim().replace(/[.!?]+$/, ""), called));
    return true;
  }

  // whileHere drops a finding that comes after the user has moved on.
  private async whileHere<T>(finding: Promise<T>): Promise<T> {
    const job = this.ports.job();
    this.waiting = job;
    const found = await finding;
    if (this.ports.job() !== job) throw new Moved();
    this.waiting = undefined;
    return found;
  }

  private async carryOut(command: Command, said: Utterance) {
    const { ports } = this;
    switch (command.do) {
      case "switch": return command.loose ? this.called(command.to.kind === "name" ? command.to.name : "", said, command.loose) : this.look(command.to, said);
      case "other": return this.another(command, said);
      case "create": return this.make(command, said);
      case "rename":
      case "unname": return this.nameHere(command, said);
      case "list": return ports.isHandsFree() ? this.another(command, said) : ports.showList();
      case "back": {
        const before = ports.before();
        if (before) this.ports.go(before.id, false);
        else ports.tell("There is no earlier conversation to go back to.");
        return undefined;
      }
      case "which": return this.sayWhich();
    }
    return undefined;
  }

  private async sayWhich() {
    const { ports } = this;
    const here = ports.here();
    if (!here) return;
    const { kind, target } = here.scope;
    const ticket = kind === "ticket" ? await this.whileHere(ports.ticket(target)) : undefined;
    ports.tell(`This is ${chatName(here, ticket)}.`);
  }

  private async renameAloud(chat: ChatName, title: string) {
    const problem = await this.rename(chat, title);
    if (problem) this.ports.tell(problem);
  }

  // The name is given by now, so not finding out is no reason to say it isn't.
  private async isShared({ id, title }: ChatState) {
    try {
      return (await this.recent()).some(other => other.id !== id && isCalled(title, other));
    } catch {
      return false;
    }
  }

  private async nameHere(command: Extract<Command, { do: "rename" | "unname" }>, said: Utterance) {
    const here = this.ports.here();
    if (!here) return;
    if (command.do === "rename") {
      if (command.title === here.title) this.ports.tell(`This chat is already called ${clip(here.title)}.`);
      else await this.renameAloud(here, command.title);
    } else if (command.loose && !(this.justRenamed && this.last?.chat === here.id)) this.ports.send(said);
    else if (this.last?.chat === here.id) await this.unname();
    else this.ports.tell("There is no earlier name to go back to.");
  }

  private async look(to: Target, said: Utterance) {
    if (to.kind === "ticket") return this.about(to, { kind: "ticket", target: to.id }, said);
    if (to.kind === "repository") {
      const repository = await this.repository(to.name);
      if (repository) return this.about({ kind: "repository", name: repository }, { kind: "repository", target: repository }, said);
    }
    return this.called(to.name, said);
  }

  // about looks for the chats of one ticket or repository.
  private async about(target: Subject, scope: ChatState["scope"], said: Utterance) {
    const { chats, next } = await this.whileHere(this.ports.chats.list({ scope, recent: true, size: page }));
    if (chats.length) {
      this.offer(targetName(target), chats, said, !!next);
      return;
    }
    if (target.kind === "ticket" && await this.whileHere(this.ports.ticket(target.id)) === "missing") {
      this.ports.tell(`There is no ticket ${target.id}.`);
      return;
    }
    this.ports.ask(said, { kind: "none", target });
  }

  // recent is the chats that a name is looked for in.
  async recent() {
    const all: ChatState[] = [];
    let next: string | undefined;
    do {
      // oxlint-disable-next-line no-await-in-loop -- a page names the next
      const found = await this.ports.chats.list({ recent: true, size: page, page: next });
      all.push(...found.chats);
      ({ next } = found);
    } while (next && all.length < searched);
    return all;
  }

  // loose: the name was said without "chat", so what has none near is for
  // the agent, and so is a name that isn't exact if it may only be that.
  private async called(name: string, said: Utterance, loose?: "asks" | "exact") {
    const all = await this.whileHere(this.recent());
    const { clear, found, alike } = find(name, named(all), !!loose);
    const matches = latestNew(found.map(({ chat }) => chat));
    const choices = this.others(matches);
    if (clear) {
      // Only now is it known to be a switch, which may have been misheard.
      if (loose && said.doubts.length) this.confirmName(name, said);
      else this.offerCalled(name, { matches, choices, alikes: this.others(alike.map(({ chat }) => chat)) }, said);
      return;
    }
    const then = loose ? [] : all.filter(chat => isSaidIn(name, madeAt(chat)));
    if (then.length) this.offer(name, then, said, false);
    // Nobody asks an agent to switch to a letter.
    else if (loose === "exact" || (loose && !matches.length && !isLetter(name))) this.ports.send(said);
    else if (loose && matches.length && !choices.length) this.ports.tell(`You’re already in ${chatName(matches[0])}.`);
    else this.ports.ask(said, near(isLetter(name) ? name.toUpperCase() : name, choices));
  }

  // another asks which of the others is meant, unless one is really called that.
  // Hands-free it does so over the list. By the button nobody could answer there.
  private async another(command: Extract<Command, { do: "other" | "list" }>, said: Utterance) {
    const name = command.do === "other" ? command.name : undefined;
    const others = this.others(await this.whileHere(this.recent()));
    const called = name ? others.filter(chat => isCalled(name, chat)) : [];
    if (name && called.length) {
      if (said.doubts.length) this.confirmName(name, said);
      else this.offer(name, called, said, false);
      return;
    }
    const choices = latestNew(others);
    if (!choices.length) this.ports.tell("There is no other conversation to go to.");
    else if (this.ports.isHandsFree()) {
      // In this order, as the microphone is off over a list that asks nothing.
      this.ports.ask(said, ofList(choices));
      this.ports.showList();
    } else if (command.do === "list") this.ports.showList(); // it has ended since
    else this.ports.ask(said, which(undefined, choices));
  }

  // alikes only sound as if they were called that. The one that is open may have
  // been heard for one of them.
  private offerCalled(name: string, { matches, choices, alikes }: Record<"matches" | "choices" | "alikes", ChatState[]>, said: Utterance) {
    if (!choices.length && alikes.length === 1) this.confirmName(alikes[0].title, said);
    else this.offer(name, [...matches, ...alikes], said, false);
  }

  private confirmName(name: string, said: Utterance) {
    this.ports.ask(said, { kind: "confirm", command: { do: "switch", to: { kind: "name", name } }, doubts: said.doubts });
  }

  private others(chats: ChatState[]) {
    const here = this.ports.here();
    return chats.filter(({ id }) => id !== here?.id);
  }

  private offer(name: string, found: ChatState[], said: Utterance, more: boolean) {
    const others = this.others(found);
    if (!others.length) this.ports.tell(`You’re already in ${chatName(found[0])}.`);
    else if (others.length === 1) this.ports.go(others[0].id, false);
    else this.ports.ask(said, which(name, others, more));
  }

  private async repository(name: string) {
    const all = await this.whileHere(this.ports.repositories());
    const { clear, found } = find(name, all.map(title => ({ title })));
    return clear && found.length === 1 ? found[0].title : undefined;
  }

  private async make(command: Extract<Command, { do: "create" }>, said: Utterance) {
    if (command.unlessNew) {
      const latest = latestNew((await this.whileHere(this.recent())).filter(isNew));
      if (latest.length) {
        this.offer(newChat, latest, said, false);
        return;
      }
    }
    let scope = { kind: "global", target: "" };
    let title = newChat;
    if (command.for?.kind === "repository") {
      const repository = await this.repository(command.for.name);
      if (!repository) {
        this.ports.tell(`There is no repository called ${clip(command.for.name)}.`);
        return;
      }
      scope = { kind: "repository", target: repository };
      title = repository;
    } else if (command.for) {
      scope = { kind: "ticket", target: command.for.id };
      title = scopeName(scope);
    }
    const settings = this.ports.here()?.settings;
    await this.request({ requestId: newRequestId(), title: command.title ?? title, unnamed: !command.title && scope.kind === "global", scope, settings }, said);
  }

  private async request(wanted: NewChat, said: Utterance) {
    const job = this.ports.job();
    try {
      const { id, title } = await this.ports.chats.create(wanted);
      // Whoever has moved on meanwhile isn't moved again.
      if (this.ports.job() === job) this.ports.go(id, true);
      else this.ports.tell(`${clip(title)} was made. It’s in the list of conversations.`);
    } catch (error) {
      if (this.ports.job() !== job) return;
      const { outcome, reason } = error instanceof VoiceChatError ? error : new VoiceChatError("unknown", "unreachable", error);
      if (outcome === "unknown") this.ports.ask(said, { kind: "unconfirmed", wanted });
      else if (reason === "missing" && wanted.scope.kind === "ticket") this.ports.tell(`There is no ticket ${wanted.scope.target}. Nothing was made.`);
      else throw error;
    }
  }
}

// ofList offers the last used of those whose names can be read out, and takes any.
function ofList(chats: ChatState[]): Ask {
  const sayable = chats.filter(isSayable);
  const offered = sayable.length ? sayable : chats;
  return { ...which(undefined, offered, offered.length < chats.length), within: chats };
}

const isNew = ({ unnamed: is, title }: ChatState) => is && title === newChat;

// latestNew leaves out all new chats but the newest, which is the one that "the
// new chat" means.
function latestNew(chats: ChatState[]) {
  const [latest] = chats.filter(isNew).toSorted((a, b) => Date.parse(b.created) - Date.parse(a.created));
  return chats.filter(chat => !isNew(chat) || chat === latest);
}

class Moved extends Error {}
