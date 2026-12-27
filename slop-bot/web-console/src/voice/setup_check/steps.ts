// What a step has the user do. listen: hear a reply. talk: say a sentence. wait:
// say nothing for a while. stop: talk over a reply. switch: go to another chat.
type Kind = "listen" | "talk" | "wait" | "stop" | "switch";

export interface Step {
  name: "listen" | "usual" | "soft" | "far" | "silence" | "other" | "stop" | "switch";
  kind: Kind;
  title: string;
  tell: string;
  say?: string;
  // What happens if all is well, so that a fault can be told from it.
  should: string;
  seconds?: number;
}

const talk = { kind: "talk", should: "Your words appear below, and you hear a short answer." } as const;

export const steps: readonly Step[] = [
  { name: "listen", kind: "listen", title: "Listen", tell: "Turn the sound up as you like it, then tap Play.", should: "You hear a short reply, with no gaps or crackling." },
  { ...talk, name: "usual", title: "Talk as usual", tell: "Hold the phone, or sit, as you usually do. Say:", say: "The review found two problems, and I have fixed them both." },
  { ...talk, name: "soft", title: "Talk softly", tell: "As if someone were asleep next door, say:", say: "Leave the kitchen quote as it is until Thursday." },
  { ...talk, name: "far", title: "From further away", tell: "At arm’s length, or a step back from the computer, say as usual:", say: "Ask the plumber for a new price before you send the quote." },
  { name: "silence", kind: "wait", title: "Say nothing", seconds: 10, tell: "Come back to where you usually are. Tap Begin, then say nothing for ten seconds.", should: "Nothing is sent." },
  { name: "other", kind: "wait", title: "Other people talking", seconds: 15, tell: "Have a video or someone else talk, a metre or two away. Then tap Begin, and say nothing yourself.", should: "Nothing of theirs is sent. It may be shown as kept back." },
  { name: "stop", kind: "stop", title: "Interrupt a reply", tell: "Turn any video off. Tap Play, and once you hear the reply, say:", say: "Stop.", should: "It goes quiet at once, and stays quiet." },
  { name: "switch", kind: "switch", title: "Switch chats", tell: "There is a second pretend chat, called Garden. Say:", say: "Switch to the garden chat.", should: "You hear “Now in Garden”. If it asks first, say “yes”." },
];
