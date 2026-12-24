import { Link } from "@slop-factory/router";
import { ArrowLeft } from "lucide-react";

export function BackToTalking({ chat }: { chat?: string }) {
  return <Link className="voice-link" to="/" search={{ view: "voice", chat }} activeOptions={{ exact: true }}><ArrowLeft aria-hidden size={17} />Back to talking</Link>;
}
