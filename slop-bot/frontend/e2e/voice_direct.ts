import { chats } from "../src/chat_api.ts";
import { DirectChat } from "../src/voice/direct_chat.ts";
import { Rig } from "./voice_rig.ts";

window.voice = new Rig(new DirectChat(chats));
