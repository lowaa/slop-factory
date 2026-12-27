import { VoiceChatError, type ChatState, type FollowEvent, type Prompt, type Snapshot, type VoiceChat, type VoiceMessage } from "../voice_chat";

export const practice = "1";
export const garden = "2";
// What there is to read aloud in Practice.
export const shortReply = "1";
export const longReply = "2";

const replies: Record<string, string> = {
  [shortReply]: "The kitchen quote is ready. It comes to four thousand two hundred and fifty dollars, and labour is most of it. The cupboards will arrive on Thursday, so the fitting can go ahead on Friday morning.",
  // No word in it sounds like "stop", which it would then take longer to act on.
  [longReply]: `I went through the garden plan this morning, and here is what I found.

The vegetable beds get the most sun along the northern fence, so the tomatoes and the beans belong there. The herbs do better near the kitchen door, where they are easy to reach while cooking.

The old lemon tree is healthy. It only needs feeding twice a year, and a good watering each week in summer. The passionfruit has outgrown its frame, so I would build a wider one before spring.

The lawn is the thirstiest part. A smaller lawn with a gravel path around it would save about a third of the water, and it would leave room for a bench under the jacaranda.

For the front of the house I would choose lavender and rosemary. Both like the dry soil there, and the bees will be glad of them.`,
};

const chatOf = (id: string, title: string): ChatState => ({
  id, title, unnamed: false, scope: { kind: "global", target: "" }, settings: { harness: "", model: "", effort: "", mode: "" }, activity: "", created: "",
  archived: false, working: false, canSteer: false, queued: [], resumable: true, workspaceUnavailable: false,
});

const refused = () => Promise.reject(new VoiceChatError("refused", "changed"));

// PretendChat is a conversation service with nobody behind it: two chats in this
// page's memory, whose agent answers everything the same way. Nothing that is
// said to it leaves the page.
export class PretendChat implements VoiceChat {
  private readonly onSent: (text: string) => void;
  private readonly chats = [chatOf(practice, "Practice"), chatOf(garden, "Garden")];
  private readonly messages: Record<string, VoiceMessage[]> = {
    [practice]: Object.entries(replies).map(([id, text]) => ({ id, role: "assistant", text, sentAt: "" })), [garden]: [],
  };
  private readonly followers = new Map<object, { chat: string; listen: (event: FollowEvent) => void }>();
  private last = Object.keys(replies).length;

  constructor(onSent: (text: string) => void) {
    this.onSent = onSent;
  }

  list() {
    return Promise.resolve({ chats: this.chats });
  }

  open(id: string): Promise<Snapshot> {
    const chat = this.chats.find(one => one.id === id);
    return chat ? Promise.resolve({ chat, messages: this.messages[id], cursor: String(this.last) }) : refused();
  }

  beginning(id: string) {
    return Promise.resolve(this.messages[id]);
  }

  create() {
    return refused();
  }

  rename() {
    return refused();
  }

  send({ chat, text, requestId }: Prompt) {
    this.onSent(text);
    const id = String(++this.last);
    const sentAt = "";
    const news: VoiceMessage[] = [{ id, role: "user", text, sentAt, requestId, turn: id }, { id: String(++this.last), role: "assistant", text: "OK, noted.", sentAt, turn: id }];
    this.messages[chat] = [...this.messages[chat], ...news];
    // Not before whoever sent it knows that it was.
    setTimeout(() => void this.tell(chat, news), 0);
    return Promise.resolve({ message: id });
  }

  private async tell(id: string, messages: VoiceMessage[]) {
    const { chat, cursor } = await this.open(id);
    for (const follower of this.followers.values()) if (follower.chat === id) follower.listen({ kind: "update", chat, messages, cursor });
  }

  follow(chat: string, _cursor: string, listen: (event: FollowEvent) => void) {
    const key = {};
    this.followers.set(key, { chat, listen });
    queueMicrotask(() => { if (this.followers.has(key)) listen({ kind: "status", status: "live" }); });
    return () => { this.followers.delete(key); };
  }

  cancel(): Promise<"not_running"> {
    return Promise.resolve("not_running");
  }

  // forget drops what was said, for when the check is over.
  forget() {
    for (const id of Object.keys(this.messages)) this.messages[id] = this.messages[id].filter(({ turn }) => !turn);
  }
}
