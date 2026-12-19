import { useCallback, useEffect, useLayoutEffect, useRef, useState } from "react";
import { Link, useRouter } from "@slop-factory/router";
import type { KeyValueStore } from "@slop-factory/storage";
import Button from "@slop-factory/ui/button";
import { ArrowLeft, ChevronRight, Menu, Unplug, X } from "lucide-react";
import { useAppearance } from "./theme";
import { Appearance } from "./appearance";
import { Empty } from "./empty";
import { Watch } from "./watch";
import type { Connection, Ticket } from "./model";
import { Navigation } from "./navigation";
import { screens, useRoute } from "./routes";
import "./shell.scss";

interface ShellProps {
  connection: Connection;
  preferences: KeyValueStore;
}

const status = { connected: "Connected", disconnected: "Disconnected", error: "Connection error" };

function TicketList({ tickets, selected }: { tickets: readonly Ticket[]; selected?: string }) {
  return (
    <ul className="tickets">
      {tickets.map(({ id, title }) => (
        <li key={id}>
          <Link to="/" search={{ view: "work", ticket: id }} replace={!!selected}
            data-ticket={id} aria-current={selected === id ? "true" : undefined}>
            <span>#{id}</span>{title}<ChevronRight aria-hidden size={18} />
          </Link>
        </li>
      ))}
    </ul>
  );
}

function Content({ connection, preferences }: ShellProps) {
  const { section, ticket, agent } = useRoute();
  const appearance = useAppearance(preferences);
  if (section.id === "watch") return <Watch agent={agent} />;
  if (section.id === "settings") {
    return (
      <div className="settings">
        <Appearance {...appearance} />
        <h2>Connection</h2>
        <p>{status[connection.state]}</p>
        {connection.state !== "connected" && (connection.retry ? (
          <Button onClick={connection.retry}>Try again</Button>
        ) : (
          <p>This standalone app has no service connection. Open the web interface
            served by Slop-bot to access your workspace.</p>
        ))}
      </div>
    );
  }
  if (connection.state === "connected") {
    if (section.id === "chat" && connection.chat) return connection.chat;
    if (section.id === "work" && connection.tickets?.length) {
      return <TicketList tickets={connection.tickets} selected={ticket} />;
    }
  }
  return <Empty connection={connection} section={section} />;
}

function usePaneFocus(menu: boolean, ticket: string | undefined, view: string) {
  const root = useRef<HTMLDivElement>(null);
  const previous = useRef({ menu, ticket, view });
  useLayoutEffect(() => {
    const last = previous.current;
    previous.current = { menu, ticket, view };
    let target = "h1";
    if (menu) target = "nav [aria-current]";
    else if (ticket) target = "aside h2";
    else if (last.ticket && last.view === view) {
      const links = root.current?.querySelectorAll<HTMLAnchorElement>("[data-ticket]");
      const trigger = Array.from(links ?? []).find(link => link.dataset.ticket === last.ticket);
      if (trigger) {
        trigger.focus({ preventScroll: true });
        return;
      }
    } else if (last.menu && last.view === view) target = ".menu-button";
    const element = root.current?.querySelector<HTMLElement>(target) ?? root.current?.querySelector("h1");
    element?.focus({ preventScroll: true });
  }, [menu, ticket, view]);
  return root;
}

function useReturn(view: string, showMenu: boolean, ticket?: string) {
  const router = useRouter();
  const close = useCallback(() => {
    // A direct link has no parent entry in this app's history.
    if (router.history.canGoBack()) router.history.back();
    else void router.navigate({ to: "/", search: { view, ticket: showMenu ? ticket : undefined }, replace: true });
  }, [router, view, showMenu, ticket]);

  useEffect(() => {
    if (!showMenu && !ticket) return undefined;
    const escape = (event: KeyboardEvent) => {
      if (event.key === "Escape" && !event.defaultPrevented) close();
    };
    window.addEventListener("keydown", escape);
    return () => window.removeEventListener("keydown", escape);
  }, [showMenu, ticket, close]);

  return close;
}

function selectedTicket(connection: Connection, ticket?: string) {
  return connection.state === "connected" ? connection.tickets?.find(t => t.id === ticket) : undefined;
}

export function Shell(props: ShellProps) {
  const { section, menu, ticket, agent } = useRoute();
  const desktop = !screens.useMatches("mobile", "down");
  const [collapsed, setCollapsed] = useState(false);
  const showMenu = !desktop && menu;
  const { connection } = props;
  const selected = selectedTicket(connection, ticket);
  const view = section.id;
  const root = usePaneFocus(showMenu, ticket, agent ?? view);
  const positions = useRef(new Map<string, number>());
  // Detach before the mobile menu hides the pane. A hidden pane reads scrollTop as zero.
  const restore = useCallback((node: HTMLDivElement | null) => {
    if (!node) return undefined;
    node.scrollTop = positions.current.get(view) ?? 0;
    return () => { positions.current.set(view, node.scrollTop); };
  }, [view]);
  const close = useReturn(view, showMenu, ticket);

  return (
    <div className="workspace">
      {connection.exposed && (
        <div className="exposure" role="alert">
          <strong>No login.</strong> Anyone who can reach this network listener has developer access.
        </div>
      )}
      <div className="shell" data-desktop={desktop} ref={root}>
        <Navigation current={view} hidden={!desktop && !menu} desktop={desktop}
          collapsed={collapsed} toggle={() => setCollapsed(!collapsed)} close={close} />
        <main hidden={showMenu || (!desktop && !!ticket)}>
          <header className="bar">
            {!desktop && (
              <Link to="/" search={{ view, agent, menu: "open" }} className="menu-button" aria-label="Open navigation">
                <Menu aria-hidden size={21} />
              </Link>
            )}
            <h1 tabIndex={-1}>{section.title}</h1>
            <span className="connection" data-state={connection.state}>
              {connection.state !== "connected" && <Unplug aria-hidden size={14} />}
              {status[connection.state]}
            </span>
          </header>
          <div className="scroll" key={view} ref={showMenu ? null : restore}>
            <Content {...props} />
          </div>
        </main>
        {ticket && !showMenu && (
          <aside aria-label="Ticket details">
            <header className="bar">
              <Button variant="ghost" onClick={close} aria-label={desktop ? "Close ticket" : "Back to work"}>
                {desktop ? <X aria-hidden size={20} /> : <><ArrowLeft aria-hidden size={18} />Back</>}
              </Button>
              <h2 tabIndex={-1}>Ticket #{ticket}</h2>
            </header>
            <div className="scroll detail" key={ticket}>
              {selected ? <><h3>{selected.title}</h3>{selected.detail}</> : <p>This ticket is unavailable.</p>}
            </div>
          </aside>
        )}
      </div>
    </div>
  );
}
