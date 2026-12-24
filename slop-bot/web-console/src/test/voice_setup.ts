import { idle, type VoiceBench } from "./voice";

export type SetBench = (bench: VoiceBench) => void;

export const phone = { viewport: { value: "phone" } };
export const parameters = {
  viewport: { options: { phone: { name: "Phone", styles: { width: "375px", height: "740px" } } } },
};

export const others: SetBench = b => {
  b.chat.recent = [{ ...idle, working: true }];
  b.chat.add({ id: "8", title: "Slop Voice planning", working: true, turn: "3" });
  b.chat.add({ id: "9", title: "Slop Factory review, the long one about every open pull request", scope: { kind: "repository", target: "slop-factory" } });
};
