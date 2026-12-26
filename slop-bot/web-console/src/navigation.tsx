import { attentionCount } from "./attention_items";
import { ExposureMark } from "./exposure";
import { Link } from "@slop-factory/router";
import Button from "@slop-factory/ui/button";
import { useQuery } from "@tanstack/react-query";
import { ArrowLeft, Bot, LayoutGrid, PanelLeftClose, PanelLeftOpen } from "lucide-react";
import type { Connection } from "./model";
import { landingPath, pages } from "./pages";
import { sections, type Section } from "./routes";
import "./navigation.scss";

interface NavigationProps {
  connection: Connection;
  // Whether Voice can be used now.
  voice: boolean;
  current: Section;
  lastChat?: { chat?: string; ask?: string; subject?: string };
  hidden: boolean;
  desktop: boolean;
  collapsed: boolean;
  toggle: () => void;
  close: () => void;
}

export function Navigation({ lastChat, connection, voice, current, hidden, desktop, collapsed, toggle, close }: NavigationProps) {
  const data = connection.snapshot;
  const counts: Partial<Record<Section, number>> = data ? {
    work: data.queue.length, agents: data.agents.length, debt: data.debt.length,
    attention: attentionCount(data),
  } : {};
  const others = (useQuery(pages).data?.length ?? 0) > 1;
  const compact = desktop && collapsed;
  const Toggle = compact ? PanelLeftOpen : PanelLeftClose;
  const label = compact ? "Expand navigation" : "Collapse navigation";
  return (
    <nav aria-label="Workspace" hidden={hidden} className={compact ? "rail compact" : "rail"}>
      <header>
        {!compact && <span className="brand"><Bot aria-hidden size={22} />Slop-bot</span>}
        {!desktop && connection.exposed && <ExposureMark />}
        {desktop ? (
          <Button variant="ghost" title={label} aria-label={label} aria-expanded={!compact} onClick={toggle}>
            <Toggle aria-hidden size={19} />
          </Button>
        ) : (
          <Button variant="ghost" onClick={close}><ArrowLeft aria-hidden size={18} />Back</Button>
        )}
      </header>
      {sections.filter(({ id }) => id !== "voice" || voice || current === "voice").map(({ id, label: name, icon: Icon }) => (
        <Link
          key={id}
          to="/"
          search={{ view: id, ...(id === "chat" ? lastChat : id === "voice" ? { chat: lastChat?.chat } : {}) }}
          replace={!desktop}
          activeOptions={{ exact: true }}
          aria-current={current === id ? "page" : undefined}
          aria-label={name}
          aria-description={counts[id] === undefined ? undefined : String(counts[id])}
          title={compact ? name : undefined}
        >
          <Icon aria-hidden size={20} />
          {!compact && name}
          {counts[id] !== undefined && <span className="badge">{counts[id]}</span>}
        </Link>
      ))}
      {others && (
        <a href={landingPath} className="pages" aria-label="All pages" title={compact ? "All pages" : undefined}>
          <LayoutGrid aria-hidden size={20} />
          {!compact && "All pages"}
        </a>
      )}
    </nav>
  );
}
