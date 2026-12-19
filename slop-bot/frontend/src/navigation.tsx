import { Link } from "@slop-factory/router";
import Button from "@slop-factory/ui/button";
import { ArrowLeft, Bot, PanelLeftClose, PanelLeftOpen } from "lucide-react";
import { sections, type Section } from "./routes";
import "./navigation.scss";

interface NavigationProps {
  current: Section;
  hidden: boolean;
  desktop: boolean;
  collapsed: boolean;
  toggle: () => void;
  close: () => void;
}

export function Navigation({ current, hidden, desktop, collapsed, toggle, close }: NavigationProps) {
  const compact = desktop && collapsed;
  const Toggle = compact ? PanelLeftOpen : PanelLeftClose;
  const label = compact ? "Expand navigation" : "Collapse navigation";
  return (
    <nav aria-label="Workspace" hidden={hidden} className={compact ? "rail compact" : "rail"}>
      <header>
        {!compact && <span className="brand"><Bot aria-hidden size={22} />Slop-bot</span>}
        {desktop ? (
          <Button variant="ghost" title={label} aria-label={label} aria-expanded={!compact} onClick={toggle}>
            <Toggle aria-hidden size={19} />
          </Button>
        ) : (
          <Button variant="ghost" onClick={close}><ArrowLeft aria-hidden size={18} />Back</Button>
        )}
      </header>
      {sections.map(({ id, label: name, icon: Icon }) => (
        <Link
          key={id}
          to="/"
          search={{ view: id }}
          replace={!desktop}
          activeOptions={{ exact: true }}
          aria-current={current === id ? "page" : undefined}
          aria-label={name}
          title={compact ? name : undefined}
        >
          <Icon aria-hidden size={20} />
          {!compact && name}
        </Link>
      ))}
    </nav>
  );
}
