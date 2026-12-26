import { useId } from "react";
import Button from "@slop-factory/ui/button";
import { TriangleAlert } from "lucide-react";
import "./exposure.scss";

const warning = <><strong>No login.</strong> Anyone who can reach this network listener has developer access.</>;

// Every page on a listener outside loopback says so: there is no login. marked:
// ExposureMark shows it, and this only tells a screen reader.
export function Exposure({ marked = false }: { marked?: boolean }) {
  return <div className={marked ? "exposure exposure--told" : "exposure"} role="alert">{warning}</div>;
}

// The same in a phone's title bar, where it takes nothing from the page. It
// can't be dismissed: only what it opens closes again.
export function ExposureMark() {
  const id = useId();
  return (
    <>
      <Button className="exposure-mark" popoverTarget={id}><TriangleAlert aria-hidden size={16} />No login</Button>
      <div id={id} className="exposure-more" popover="auto">{warning}</div>
    </>
  );
}
