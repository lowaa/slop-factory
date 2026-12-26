import { idle, reply, said, type VoiceBench } from "./voice";

export type SetBench = (bench: VoiceBench) => void;

export const phone = { viewport: { value: "phone" } };
export const shortPhone = { viewport: { value: "shortPhone" } };
export const galaxy = { viewport: { value: "galaxy" } };
export const parameters = {
  viewport: { options: {
    phone: { name: "Phone", styles: { width: "375px", height: "740px" } },
    galaxy: { name: "Galaxy S24", styles: { width: "360px", height: "780px" } },
    // With the browser's own bars in view.
    shortPhone: { name: "Short phone", styles: { width: "360px", height: "672px" } },
  } },
};

export const others: SetBench = b => {
  b.chat.recent = [{ ...idle, working: true }];
  b.chat.add({ id: "8", title: "Slop Voice planning", working: true, turn: "3" });
  b.chat.add({ id: "9", title: "Slop Factory review, the long one about every open pull request", scope: { kind: "repository", target: "slop-factory" } });
};

// None is called "long road", and each comes close.
export const nearLongRoad: SetBench = b => {
  b.chat.add({ id: "8", title: "Long job" });
  b.chat.add({ id: "9", title: "Long running tests" });
  b.chat.add({ id: "10", title: "Long review of every open pull request", scope: { kind: "repository", target: "slop-factory" } });
};

// Longer than a phone's screen. A prompt sent next is message 10.
export const conversation: SetBench = b => {
  const messages = Array.from({ length: 8 }, (_, i) => i % 2
    ? reply(String(i + 1), String(i), `Answer ${i + 1}. ` + "It goes on for a few lines, as a reply does. ".repeat(8))
    : said(String(i + 1), `Question ${i + 1}?`));
  b.chat.snapshots[7] = { chat: idle, messages, cursor: "8" };
};
