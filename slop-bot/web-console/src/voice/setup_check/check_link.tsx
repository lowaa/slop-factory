import { Link } from "@slop-factory/router";
import { ClipboardCheck } from "lucide-react";

export function CheckLink({ chat }: { chat?: string }) {
  return <Link className="voice-link" to="/" search={{ view: "voice", chat, panel: "check" }}><ClipboardCheck aria-hidden size={17} />Check my setup</Link>;
}
