import {
  microphoneHelp, microphoneProblem, PushToTalk, StreamError, VoiceSession,
  type Doubt, type MicrophoneOptions, type Player, type ReadinessWatch, type SessionEvents, type SpeechSource, type TalkState, type VoiceTransport,
} from "@slop-factory/voice";
import { Outbox, type ChatName, type Question } from "./outbox";
import { parseAnswer, parseCommand } from "./phrases";
import { askAgain, askAloud, hint } from "./questions";
import { Replies } from "./replies";
import { Store } from "./store";
import { Switchboard, type CommandQuestion } from "./switchboard";
import { VoiceChatError, type ChatState, type FollowEvent, type VoiceChat, type VoiceMessage } from "./voice_chat";
import { arrival, type TicketTitle } from "./wording";

type Speaker = Player & { unlock(): Promise<void>; close(): Promise<void> };

export interface DeskParts {
  chat: VoiceChat;
  readiness: ReadinessWatch;
  transport: VoiceTransport;
  speaker: () => Speaker;
  // What Console knows, for finding and naming chats.
  ticket: (id: string) => Promise<TicketTitle>;
  repositories: () => Promise<string[]>;
  // A test's own.
  openMicrophone?: (options: MicrophoneOptions) => Promise<{ release(): void }>;
}

export interface DeskState {
  chat?: ChatState;
  // Why there is no chat.
  problem?: "missing" | "unreachable";
  messages: VoiceMessage[];
  // Whether the chat is being followed, and so whether replies arrive.
  following: Extract<FollowEvent, { kind: "status" }>["status"];
  // The connection to Slop Voice.
  voice: "closed" | "opening" | "open" | "lost";
  talk: TalkState;
  // What was said is being written down.
  transcribing: boolean;
  sending: boolean;
  question?: Question;
  // About a command to the page. It comes before the other.
  command?: CommandQuestion;
  // A chat is being looked for or made.
  seeking: boolean;
  // Something is being read aloud. reading: it is a reply.
  speaking: boolean;
  reading: boolean;
  // What the page last said of itself, until the next press.
  announcement?: string;
  // The last thing that went wrong, until the next press.
  notice?: string;
}

interface Call {
  session: VoiceSession;
  speaker: Speaker;
  opened: Promise<VoiceSession>;
  // What each utterance without a transcript yet is for.
  readonly said: Map<number, Said>;
  readonly playing: Map<string, SpeechSource>;
}

interface Said {
  chat: ChatName;
  // The question it answers, if one was open when it was begun. It is never
  // sent to the agent.
  answers?: string;
}

interface Words {
  text: string;
  source: SpeechSource;
}

// What the desk needs of the page that shows it.
export interface DeskPage {
  // Shows a chat, as if the user had chosen it.
  go: (chat: string) => void;
  showList: (chat: string) => void;
}

const nothing: DeskState = { messages: [], following: "connecting", voice: "closed", talk: "off",
  transcribing: false, sending: false, seeking: false, speaking: false, reading: false };

const inputFailures: Record<string, string> = {
  too_long: "That was too long to take in one go, so it wasn’t sent. Try again in shorter parts.",
  disconnected: "The connection was lost before that was written down, so it wasn’t sent. Say it again.",
};

const unrecorded = "Nothing was recorded. Hold until it says Listening, then talk.";
// The same until something else is asked, whatever is typed meanwhile.
const identity = ({ command, question }: Pick<DeskState, "command" | "question">) =>
  command ? "command " + command.key : question && JSON.stringify([question.key, question.why, question.doubts]);

const unread = "Couldn’t read the reply aloud. It’s on screen.";

// VoiceDesk is a spoken conversation with one chat after another. It outlives
// the page that shows it, so that what was said and not yet sent isn't lost
// by looking elsewhere, but the microphone, the sound and the connections
// don't.
export class VoiceDesk {
  readonly state = new Store(nothing);
  readonly level = new Store(0);
  readonly readiness: ReadinessWatch;
  readonly chats: VoiceChat;
  private readonly parts: DeskParts;
  private readonly outbox: Outbox;
  readonly switchboard: Switchboard;
  private page?: DeskPage;
  private readonly replies = new Replies();
  private readonly talk: PushToTalk;
  private call?: Call;
  private entered?: () => void;
  // Replaced at each selection, as the same chat may be opened again before
  // it answered the first time.
  private visit?: { id: string; unfollow?: () => void; arrived?: "switched" | "created" };
  private cursor = "";
  // What came to be read aloud while the user was talking.
  private unsaid: Words[] = [];
  private talking?: Said;
  // The chat before this one.
  private before?: ChatName;
  private created?: string;
  // How far each chat had got when the user left it.
  private readonly left = new Map<string, string>();
  // The question last read aloud, and the one that was answered unclearly.
  private asked?: string;
  private unclear?: string;

  constructor(parts: DeskParts) {
    this.parts = parts;
    this.readiness = parts.readiness;
    this.chats = parts.chat;
    this.outbox = new Outbox({
      selected: () => this.visit?.id,
      look: (chat, fresh) => this.look(chat, fresh),
      send: prompt => parts.chat.send(prompt),
      delivered: (chat, message) => { if (chat === this.visit?.id) this.replies.expect(message); },
      changed: () => this.changed(),
    });
    this.switchboard = new Switchboard({
      chats: parts.chat, repositories: parts.repositories, ticket: parts.ticket,
      here: () => this.state.snapshot().chat,
      before: () => this.before,
      go: (chat, created) => {
        if (created) this.created = chat;
        this.page?.go(chat);
      },
      showList: () => { if (this.visit) this.page?.showList(this.visit.id); },
      tell: text => this.announce(text),
      send: said => this.outbox.add(said, true),
      changed: () => this.changed(),
    });
    this.talk = new PushToTalk({
      onState: talk => {
        this.update({ talk });
        if (talk === "off") this.level.set(0);
      },
      onLevel: level => this.level.set(level),
      onProblem: problem => this.update({ notice: microphoneHelp[problem] }),
      openMicrophone: parts.openMicrophone,
    });
  }

  // enter is for as long as the page is shown. The connection is opened
  // before the first press, so that a hold is listening sooner.
  enter(page: DeskPage) {
    this.page = page;
    if (this.entered) return;
    const connect = () => {
      const { voice } = this.state.snapshot();
      if (voice === "closed" && this.readiness.snapshot()?.status === "ready" && !this.microphoneProblem()) this.dial("first");
    };
    this.entered = this.readiness.subscribe(connect);
    connect();
  }

  leave() {
    this.entered?.();
    this.entered = undefined;
    this.page = undefined;
    this.hangUp();
    this.update({ voice: "closed" });
    this.select(undefined);
  }

  // unlock lets the page speak: a browser allows it only from a tap's handler.
  unlock() {
    this.call?.speaker.unlock().catch(() => { /* what is said is on screen */ });
  }

  // news is what is worth knowing of a chat before going back to it.
  news(chat: ChatState): "waiting" | "working" | "new" | undefined {
    if (this.outbox.waits(chat.id)) return "waiting";
    if (chat.working) return "working";
    const left = this.left.get(chat.id);
    return left !== undefined && chat.id !== this.visit?.id && left !== chat.activity ? "new" : undefined;
  }

  // select moves to a chat, which is announced unless it is the first.
  select(id: string | undefined) {
    const last = this.visit;
    if (id === last?.id) return;
    last?.unfollow?.();
    const { chat, problem: _problem, notice: _notice, announcement: _announcement, ...rest } = this.state.snapshot();
    if (last && chat) this.left.set(chat.id, chat.activity);
    if (last && chat && id) this.before = { id: chat.id, title: chat.title };
    this.visit = id ? { id, arrived: this.created === id ? "created" : last && "switched" } : undefined;
    this.created = undefined;
    this.replies.forget();
    this.stopSpeaking();
    this.state.set({ ...rest, chat: undefined, messages: [], following: "connecting" });
    this.switchboard.reset();
    void this.open();
  }

  // retry opens a chat that couldn't be.
  retry() {
    if (!this.state.snapshot().problem) return;
    this.update({ problem: undefined });
    void this.open();
  }

  microphoneProblem() {
    return this.parts.openMicrophone ? undefined : microphoneProblem();
  }

  // press starts taking down what is said. It also silences a reply, but
  // never stops the agent's work.
  press() {
    const state = this.state.snapshot();
    const { chat } = state;
    const open = state.command ?? state.question;
    if (!chat || (open && !open.aloud) || this.microphoneProblem()) return;
    this.stopSpeaking();
    this.update({ notice: undefined, announcement: undefined });
    const call = this.call ?? this.dial("recovery");
    this.unlock();
    // An answer begins once the question is silent, so it can't be the
    // question's own words, heard through the microphone.
    this.talking = { chat: { id: chat.id, title: chat.title }, answers: identity(state) };
    this.talk.press(call.opened);
  }

  release() {
    if (this.talk.state === "off") return;
    const utterance = this.talk.release();
    if (utterance === undefined) this.update({ notice: unrecorded });
    else this.call?.said.set(utterance, this.talking!);
    this.transcribing();
    this.sayUnsaid();
  }

  discard() {
    const { state } = this.talk;
    if (state === "off") return;
    this.talk.discard();
    // The browser's question about the microphone ends the first hold.
    this.update({ notice: state === "opening" ? unrecorded : "Discarded. Nothing was sent." });
    this.sayUnsaid();
  }

  stopSpeaking() {
    this.unsaid = [];
    const { session, playing } = this.call ?? {};
    for (const id of playing?.keys() ?? []) session!.stopPlayback(id);
  }

  answer(key: number, text: string) {
    this.outbox.answer(key, text);
  }

  revise(key: number, text: string) {
    this.outbox.revise(key, text);
  }

  forget(key: number) {
    this.outbox.discard(key);
  }

  private update(change: Partial<DeskState>) {
    this.state.set({ ...this.state.snapshot(), ...change });
  }

  private changed() {
    this.update({
      question: this.outbox.question, sending: this.outbox.sending,
      command: this.switchboard.question, seeking: this.switchboard.busy,
    });
    void this.ask();
  }

  // ask reads a new question aloud, once.
  private async ask() {
    const { command, question, chat } = this.state.snapshot();
    const open = command ?? question;
    const id = identity({ command, question });
    // Until the chat is open its name comes first.
    if (!chat || id === this.asked) return;
    this.asked = id;
    if (!open?.aloud) return;
    const text = await askAloud(open, this.parts.ticket);
    // Whoever is answering has read it.
    const answering = this.talk.state !== "off" && this.talking?.answers === id;
    if (this.asked === id && !answering && this.state.snapshot().voice === "open") this.speak({ text, source: "announcement" });
  }

  private async look(id: string, fresh: boolean) {
    const { chat } = this.state.snapshot();
    if (!fresh && chat?.id === id) return { chat, cursor: this.cursor };
    return this.chats.open(id);
  }

  private async open() {
    const { visit } = this;
    if (!visit) return;
    const { id } = visit;
    try {
      const { chat, messages, cursor } = await this.chats.open(id);
      if (this.visit !== visit) return;
      this.cursor = cursor;
      this.update({ chat, messages });
      visit.unfollow = this.chats.follow(id, cursor, event => { if (this.visit === visit) this.followed(event); });
      await this.arrive(visit, chat);
    } catch (error) {
      if (this.visit !== visit) return;
      const gone = error instanceof VoiceChatError && error.outcome === "refused";
      this.update({ problem: gone ? "missing" : "unreachable" });
    }
  }

  // arrive says which chat this is now, and then what it asks.
  private async arrive(visit: NonNullable<VoiceDesk["visit"]>, chat: ChatState) {
    if (visit.arrived) {
      const left = this.left.get(chat.id);
      const { kind, target } = chat.scope;
      const ticket = kind === "ticket" ? await this.parts.ticket(target) : undefined;
      if (this.visit !== visit) return;
      this.announce(arrival(chat, { created: visit.arrived === "created", news: left !== undefined && left !== chat.activity, ticket }));
    }
    this.asked = undefined;
    this.changed();
  }

  // announce shows the page's own words, and says them if it can.
  private announce(announcement: string) {
    this.update({ announcement });
    if (this.state.snapshot().voice === "open") this.speak({ text: announcement, source: "announcement" });
  }

  private followed(event: FollowEvent) {
    if (event.kind === "status") {
      this.update({ following: event.status });
      return;
    }
    const { chat, messages } = event;
    this.cursor = event.cursor;
    if (event.kind === "history") {
      this.update({ chat, messages });
    } else {
      const known = this.state.snapshot().messages;
      this.update({ chat, messages: messages.length ? known.concat(messages) : known });
    }
    for (const { requestId, id } of messages) if (requestId) this.outbox.stored(requestId, id);
    // What is new in a history can't be told from what is old.
    if (event.kind === "update") this.hear(chat, messages);
  }

  private hear(chat: ChatState, messages: VoiceMessage[]) {
    for (const { text } of this.replies.take(chat, messages, this.state.snapshot().following === "live")) {
      if (text === undefined) this.update({ notice: "A reply came while this page was disconnected, so it wasn’t read aloud. It’s on screen." });
      else this.speak({ text, source: "reply" });
    }
  }

  // speak waits for the user to finish talking.
  private speak(words: Words) {
    if (this.talk.state === "off") this.say(words);
    else this.unsaid.push(words);
  }

  private sayUnsaid() {
    for (const words of this.unsaid.splice(0)) this.say(words);
  }

  private say({ text, source }: Words) {
    if (this.state.snapshot().voice !== "open") {
      if (source === "reply") this.update({ notice: unread });
      return;
    }
    const { playing, session } = this.call!;
    playing.set(session.speak(text, "", { source }), source);
    this.speaking();
  }

  private speaking() {
    const sources = [...this.call?.playing.values() ?? []];
    this.update({ speaking: sources.length > 0, reading: sources.includes("reply") });
  }

  private dial(reason: "first" | "recovery"): Call {
    const speaker = this.parts.speaker();
    const mine = (act: () => void) => { if (this.call === call) act(); };
    const events: SessionEvents = {
      onTranscript: t => mine(() => { if (t.final) this.heard(t); }),
      onInputFailed: f => mine(() => this.unheard(f)),
      onPlaybackEnded: e => mine(() => this.played(e)),
      onEnded: () => mine(() => this.lost()),
    };
    const session = new VoiceSession({ mode: "push_to_talk", transport: this.parts.transport, player: speaker, ...events });
    const opened = session.start(reason).then(() => session);
    const call: Call = { session, speaker, opened, said: new Map(), playing: new Map() };
    this.call = call;
    this.update({ voice: "opening" });
    opened.then(
      () => mine(() => this.update({ voice: "open" })),
      (error: unknown) => mine(() => {
        this.lost();
        if (error instanceof StreamError && error.failure === "limit") {
          this.update({ notice: "Slop Voice is in use as much as it allows. Try again in a moment." });
        }
      }),
    );
    return call;
  }

  private lost() {
    this.hangUp();
    this.update({ voice: "lost" });
    this.readiness.recheck();
  }

  private hangUp() {
    const { call } = this;
    this.call = undefined;
    this.unsaid = [];
    this.talk.discard();
    // Whoever comes back later may not know what was asked.
    this.outbox.hush();
    this.switchboard.hush();
    call?.session.close();
    call?.speaker.close().catch(() => { /* already closed */ });
    this.update({ transcribing: false, speaking: false, reading: false });
  }

  private transcribing() {
    this.update({ transcribing: !!this.call?.said.size });
  }

  private heard({ utterance, text, doubts }: { utterance: number; text: string; doubts: Doubt[] }) {
    const said = this.call!.said.get(utterance);
    this.call!.said.delete(utterance);
    this.transcribing();
    if (!said) return;
    const { chat, answers } = said;
    const words = { chat, text: text.trim(), doubts };
    if (answers) this.answered(answers, words);
    else if (words.text) this.obey(words);
    else this.update({ notice: "No words were heard, so nothing was sent. Try again." });
  }

  // obey does what the page was told, and sends the agent everything else.
  private obey(words: { chat: ChatName; text: string; doubts: Doubt[] }) {
    const command = parseCommand(words.text);
    if (!command) this.outbox.add(words);
    else if (words.chat.id === this.visit?.id) this.switchboard.run(command, words);
    else this.update({ notice: `You said “${words.text}” and have moved since, so nothing was done.` });
  }

  private answered(id: string, { text, doubts }: { text: string; doubts: Doubt[] }) {
    const { command, question } = this.state.snapshot();
    if (identity({ command, question }) !== id) {
      this.update({ notice: "That was already settled, so what you said did nothing." });
      return;
    }
    const unclear = doubts.some(({ reason }) => reason === "unclear");
    if (command ? this.switchboard.respond(text, unclear) : this.decide(question!, text, unclear)) return;
    const again = this.unclear !== id;
    this.unclear = id;
    const open = (command ?? question)!;
    this.update({ notice: (text ? `That sounded like “${text}”. ` : "No words were heard. ") + hint(open) });
    if (again) this.speak({ text: askAgain(open), source: "announcement" });
  }

  // decide takes an answer about something to send, if it was one.
  private decide({ key, text, why }: Question, said: string, unclear: boolean) {
    const answer = parseAnswer(said);
    if (answer?.is === "no") {
      this.outbox.discard(key);
      this.update({ notice: "Discarded. Nothing was sent." });
      return true;
    }
    if (answer?.is === "number") return why === "doubts" && this.outbox.correct(key, answer.id);
    if (answer?.is !== "yes" || unclear || !text.trim()) return false;
    this.outbox.answer(key, text);
    return true;
  }

  private unheard({ utterance, reason }: { utterance: number; reason: string }) {
    // It can fail while it is still being said.
    if (!this.call!.said.delete(utterance)) this.talk.discard();
    this.transcribing();
    this.update({ notice: inputFailures[reason] ?? "Couldn’t write that down, so it wasn’t sent. Try again." });
  }

  private played({ playbackId, reason }: { playbackId: string; reason: string }) {
    const { playing } = this.call!;
    const source = playing.get(playbackId);
    playing.delete(playbackId);
    this.speaking();
    // The page's own words are on screen as it is.
    if (reason === "failed" && source === "reply") this.update({ notice: unread });
  }
}
