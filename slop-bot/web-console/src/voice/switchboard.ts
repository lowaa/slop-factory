import type { Doubt } from "@slop-factory/voice";
import { newRequestId } from "../request_id";
import type { ChatName, Utterance } from "./outbox";
import type { HeldWords } from "./held";
import { heldOrder } from "./held_orders";
import { choiceAmong, find, isCalled, isLetter, isSaidIn, parseAnswer, soundsCalled, type Answer, type Command, type Target } from "./phrases";
import { VoiceChatError, type ChatState, type NewChat, type VoiceChat } from "./voice_chat";
import { chatName, clip, madeAt, newChat, newName, scopeName, targetName, type TicketTitle } from "./wording";

// What the user is asked about a command. confirm: it may have been misheard.
// which: several chats go by that name, or, without a name, any but the open one
// was asked for. near: none goes by it, though these are close. none: there is no
// chat about that yet. unconfirmed: a new chat may or may not have been made. held:
// the user wants something sent that was held back, and has to hear what it is first.
export type Ask =
  | { kind: "confirm"; command: Command; doubts: Doubt[] }
  | { kind: "which"; name?: string; choices: ChatState[]; more: boolean }
  | { kind: "near"; name: string; choices: ChatState[]; more: boolean }
  | { kind: "none"; target: Subject }
  | { kind: "held"; held: number }
  | { kind: "unconfirmed"; wanted: NewChat };

type Subject = Exclude<Target, { kind: "name" }>;

export interface CommandQuestion extends Utterance {
  key: number;
  aloud: boolean;
  ask: Ask;
}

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
  go: (chat: string, created: boolean) => void;
  showList: () => void;
  renamed: (chat: ChatState) => void;
  tell: (text: string) => void;
  // Sends the words to the agent after all. read: the user has seen them.
  send: (said: Utterance, read: boolean) => void;
  // What was held back is to be sent, or not.
  sendHeld: (key: number) => void;
  dismissHeld: (key: number, all: boolean) => void;
  changed: () => void;
}

// How many are read out, and how many recent chats a name is looked for in.
const mostChoices = 3;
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

// Switchboard finds, names and makes chats, for a tap or for something said. What it
// finds only opens another chat: nothing here ends a turn.
export class Switchboard {
  private readonly ports: SwitchboardPorts;
  private asking?: CommandQuestion;
  // The one under way. Replaced or dropped, it does nothing more.
  private job?: object;
  private keys = 0;
  private last?: Renamed;
  // Nothing has been asked of the agent since the last renaming.
  private justRenamed = false;
  // How often something was asked of the agent.
  private asks = 0;

  constructor(ports: SwitchboardPorts) {
    this.ports = ports;
  }

  get question() {
    return this.asking;
  }

  get busy() {
    return !!this.job;
  }

  get renamed() {
    return this.last;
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

  // reset drops what was asked for in a chat that the user has left.
  reset() {
    this.asking = undefined;
    this.job = undefined;
    this.ports.changed();
  }

  hush() {
    if (this.asking) this.asking = { ...this.asking, aloud: false };
    this.ports.changed();
  }

  run(command: Command, said: Utterance) {
    const { doubts } = said;
    // One said without "chat" is asked about once it is known to be a switch.
    if (doubts.length && ((command.do === "switch" && !command.loose) || command.do === "create")) {
      this.ask(said, { kind: "confirm", command, doubts });
      return;
    }
    this.start(() => this.carryOut(command, said));
  }

  // create makes a chat like the open one, for a tap.
  create() {
    this.start(() => this.make({ do: "create" }, { chat: { id: "", title: "" }, text: "", doubts: [] }));
  }

  // respond takes an answer given by voice, and reports whether it was one.
  respond(text: string, unclear: boolean): boolean {
    const asked = this.asking;
    if (!asked) return false;
    if (asked.ask.kind === "held") return this.aboutHeld(asked.key, asked.ask.held, { text, unclear });
    const answer = parseAnswer(text);
    if (answer?.is === "no") this.drop(asked.key);
    else if (answer?.is === "message") this.asMessage(asked.key);
    else if (answer?.is === "number") return this.numbered(asked, answer.id);
    else return !unclear && this.chosen(asked, text, answer);
    return true;
  }

  // picks reports whether an answer is the name of just one of the chats that
  // are asked about.
  picks(text: string) {
    const ask = this.asking?.ask;
    return (ask?.kind === "which" || ask?.kind === "near") && !!nameChosen(ask.choices, text);
  }

  // askIfCalled asks about a word that may be a chat's name said by itself, and
  // reports whether any chat is called that. It holds nothing else up.
  async askIfCalled(said: Utterance): Promise<boolean> {
    const answer = parseAnswer(said.text);
    const { asks } = this;
    const taken = () => this.asks !== asks || this.busy || !!this.asking || this.ports.here()?.id !== said.chat.id;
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
    else this.ask(said, which(said.text.trim().replace(/[.!?]+$/, ""), called));
    return true;
  }

  // askHeld asks whether to send what was held back.
  askHeld(words: HeldWords) {
    this.ask(words, { kind: "held", held: words.key });
  }

  // leaveHeld is for when that was sent or dismissed at a tap.
  leaveHeld(key: number) {
    const ask = this.asking?.ask;
    if (ask?.kind === "held" && ask.held === key) this.reset();
  }

  private aboutHeld(key: number, held: number, { text, unclear }: { text: string; unclear: boolean }) {
    const is = parseAnswer(text)?.is;
    const order = heldOrder(text);
    if (order?.do === "dismiss" && order.all) {
      this.reset();
      this.ports.dismissHeld(held, true);
    } else if (is === "no" || order?.do === "dismiss") this.drop(key);
    else if (!unclear && (is === "yes" || is === "message" || order?.do === "send")) this.accept(key);
    else return false;
    return true;
  }

  // accept is a tap on the button that says yes.
  accept(key: number) {
    const asked = this.asked(key);
    if (!asked) return;
    const { ask } = asked;
    if (ask.kind === "confirm") this.start(() => this.carryOut(ask.command, asked));
    else if (ask.kind === "none") this.start(() => this.make({ do: "create", for: ask.target }, asked));
    else if (ask.kind === "unconfirmed") this.start(() => this.request(ask.wanted, asked));
    else if (ask.kind === "held") {
      this.reset();
      this.ports.sendHeld(ask.held);
    }
  }

  pick(key: number, chat: string) {
    if (this.asked(key)) this.open(chat);
  }

  drop(key: number) {
    const ask = this.asked(key)?.ask;
    if (!ask) return;
    this.reset();
    if (ask.kind === "held") this.ports.dismissHeld(ask.held, false);
  }

  asMessage(key: number) {
    const asked = this.asked(key);
    if (!asked) return;
    this.reset();
    this.ports.send(asked, true);
  }

  private asked(key: number) {
    return this.asking?.key === key ? this.asking : undefined;
  }

  private ask({ chat, text, doubts }: Utterance, ask: Ask) {
    this.asking = { key: ++this.keys, chat, text, doubts, ask, aloud: ask.kind !== "unconfirmed" };
    this.job = undefined;
    this.ports.changed();
  }

  // A number is another ticket, which is asked about too: it is no more
  // certain than the first. For chats to choose from it is a part of a name.
  private numbered(asked: CommandQuestion, id: string) {
    const { ask } = asked;
    if (ask.kind === "which" || ask.kind === "near") return this.chosen(asked, id);
    const ticket: Subject = { kind: "ticket", id };
    const doubts: Doubt[] = [{ words: id, reason: "corrected" }];
    if (ask.kind === "none" && ask.target.kind === "ticket") {
      this.ask(asked, { kind: "confirm", command: { do: "switch", to: ticket }, doubts });
      return true;
    }
    if (ask.kind !== "confirm") return false;
    const { command } = ask;
    if (command.do === "switch" && command.to.kind === "ticket") {
      this.ask(asked, { kind: "confirm", command: { do: "switch", to: ticket }, doubts });
    } else if (command.do === "create" && command.for?.kind === "ticket") {
      this.ask(asked, { kind: "confirm", command: { ...command, for: ticket }, doubts });
    } else return false;
    return true;
  }

  private chosen({ key, ask }: CommandQuestion, text: string, answer?: Answer) {
    if (ask.kind !== "which" && ask.kind !== "near") {
      if (answer?.is !== "yes") return false;
      this.accept(key);
      return true;
    }
    const chat = choiceOf(ask, text, answer);
    if (chat) this.open(chat.id);
    return !!chat;
  }

  // start does one thing at a time, for as long as the user stays here.
  private start(work: () => Promise<void>) {
    const job = {};
    this.job = job;
    this.asking = undefined;
    this.ports.changed();
    void (async () => {
      let problem = "";
      try {
        await work();
      } catch (error) {
        problem = failures[error instanceof VoiceChatError ? error.reason : "unreachable"];
      }
      if (this.job !== job) return;
      this.job = undefined;
      this.ports.changed();
      if (problem) this.ports.tell(problem);
    })();
  }

  // whileHere drops a finding that comes after the user has moved on.
  private async whileHere<T>(finding: Promise<T>): Promise<T> {
    const { job } = this;
    const found = await finding;
    if (this.job !== job) throw new Moved();
    return found;
  }

  private open(chat: string, created = false) {
    this.reset();
    this.ports.go(chat, created);
  }

  private async carryOut(command: Command, said: Utterance) {
    const { ports } = this;
    switch (command.do) {
      case "switch": return command.loose ? this.called(command.to.kind === "name" ? command.to.name : "", said, command.loose) : this.look(command.to, said);
      case "other": return this.another(command.name, said);
      case "create": return this.make(command, said);
      case "rename":
      case "unname": return this.nameHere(command, said);
      case "list": return ports.showList();
      case "back": {
        const before = ports.before();
        if (before) this.open(before.id);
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
    } else if (command.loose && !(this.justRenamed && this.last?.chat === here.id)) this.ports.send(said, false);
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
    this.ask(said, { kind: "none", target });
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
    else if (loose === "exact" || (loose && !matches.length && !isLetter(name))) this.ports.send(said, false);
    else if (loose && matches.length && !choices.length) this.ports.tell(`You’re already in ${chatName(matches[0])}.`);
    else this.ask(said, { kind: "near", name: isLetter(name) ? name.toUpperCase() : name, choices: choices.slice(0, mostChoices), more: false });
  }

  // another asks which of the others is meant, unless one is really called that.
  private async another(name: string | undefined, said: Utterance) {
    const others = this.others(await this.whileHere(this.recent()));
    const called = name ? others.filter(chat => isCalled(name, chat)) : [];
    if (name && called.length) {
      if (said.doubts.length) this.confirmName(name, said);
      else this.offer(name, called, said, false);
      return;
    }
    const choices = latestNew(others);
    if (choices.length) this.ask(said, which(undefined, choices));
    else this.ports.tell("There is no other conversation to go to.");
  }

  // alikes only sound as if they were called that. The one that is open may have
  // been heard for one of them.
  private offerCalled(name: string, { matches, choices, alikes }: Record<"matches" | "choices" | "alikes", ChatState[]>, said: Utterance) {
    if (!choices.length && alikes.length === 1) this.confirmName(alikes[0].title, said);
    else this.offer(name, [...matches, ...alikes], said, false);
  }

  private confirmName(name: string, said: Utterance) {
    this.ask(said, { kind: "confirm", command: { do: "switch", to: { kind: "name", name } }, doubts: said.doubts });
  }

  private others(chats: ChatState[]) {
    const here = this.ports.here();
    return chats.filter(({ id }) => id !== here?.id);
  }

  private offer(name: string, found: ChatState[], said: Utterance, more: boolean) {
    const others = this.others(found);
    if (!others.length) this.ports.tell(`You’re already in ${chatName(found[0])}.`);
    else if (others.length === 1) this.open(others[0].id);
    else this.ask(said, which(name, others, more));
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
    const { job } = this;
    try {
      const { id, title } = await this.ports.chats.create(wanted);
      // Whoever has moved on meanwhile isn't moved again.
      if (this.job === job) this.open(id, true);
      else this.ports.tell(`${clip(title)} was made. It’s in the list of conversations.`);
    } catch (error) {
      if (this.job !== job) return;
      const { outcome, reason } = error instanceof VoiceChatError ? error : new VoiceChatError("unknown", "unreachable", error);
      if (outcome === "unknown") this.ask(said, { kind: "unconfirmed", wanted });
      else if (reason === "missing" && wanted.scope.kind === "ticket") this.ports.tell(`There is no ticket ${wanted.scope.target}. Nothing was made.`);
      else throw error;
    }
  }
}

// choiceOf is the chat that an answer chooses. Its name comes before a place,
// as "second" may be a part of it.
function choiceOf({ name, choices }: Extract<Ask, { kind: "which" | "near" }>, text: string, answer?: Answer) {
  if (answer?.is === "choice") return choices.at(answer.at);
  if (answer?.is === "yes") return choices.length === 1 ? choices[0] : undefined;
  const chosen = nameChosen(choices, text);
  if (chosen) return chosen;
  const among = name ? choiceAmong(text, name) : undefined;
  return among?.is === "choice" ? choices.at(among.at) : undefined;
}

// nameChosen is the only one of the choices that goes by a name, or that sounds
// as if it did.
function nameChosen(choices: ChatState[], text: string) {
  const { clear, found, alike } = find(text, named(choices));
  const all = clear ? [...found, ...alike] : found.filter(one => soundsCalled(text, one));
  return all.length === 1 ? all[0].chat : undefined;
}

const which = (name: string | undefined, chats: ChatState[], more = false): Ask =>
  ({ kind: "which", name, choices: chats.slice(0, mostChoices), more: more || chats.length > mostChoices });

const isNew = ({ unnamed: is, title }: ChatState) => is && title === newChat;

// latestNew leaves out all new chats but the newest, which is the one that "the
// new chat" means.
function latestNew(chats: ChatState[]) {
  const [latest] = chats.filter(isNew).toSorted((a, b) => Date.parse(b.created) - Date.parse(a.created));
  return chats.filter(chat => !isNew(chat) || chat === latest);
}

class Moved extends Error {}

const named = (chats: ChatState[]) => chats.map(chat => ({ chat, title: chat.title, also: scopeName(chat.scope) }));
