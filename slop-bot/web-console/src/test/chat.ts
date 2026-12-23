import { create } from "@bufbuild/protobuf";
import { ChatSchema, GetChatOptionsResponseSchema } from "../../../webapi/gen/slopbot/web/v1/chat_pb";

export const options = create(GetChatOptionsResponseSchema, {
  defaultHarness: "example",
  harnesses: [
    { name: "example", available: true, defaultModel: "example/model", efforts: ["low", "high"], turnScopedSteer: true },
    { name: "alternate", available: true },
    { name: "offline" },
  ],
  repositories: ["sample"], capacity: 2, queueLimit: 4,
});

export const running = create(ChatSchema, {
  id: 7n, title: "Review component", pinned: true, live: true, turnId: 43n, canSteer: true,
  scope: { kind: "ticket", target: "7" },
  settings: { harness: "example", repository: "sample", mode: "management" },
});

export const phone = { viewport: { value: "phone" } };
export const parameters = {
  viewport: { options: { phone: { name: "Phone", styles: { width: "320px", height: "680px" } } } },
};
