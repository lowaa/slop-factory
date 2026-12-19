import { CommandProvider } from "./commands";
import { useCallback, useEffect, useLayoutEffect, useRef, useState } from "react";
import { Link, useRouter } from "@slop-factory/router";
import type { KeyValueStore } from "@slop-factory/storage";
import Button from "@slop-factory/ui/button";
import { ArrowLeft, Menu, Unplug, X } from "lucide-react";
import { useAppearance } from "./theme";
import { Appearance } from "./appearance";
import { ChatWorkspace } from "./chat";
import { ChatMemory } from "./chat_draft";
import { Watch } from "./watch";
import { Dashboard } from "./dashboard";
import { TicketDetail } from "./ticket_detail";
import { Empty } from "./empty";
import type { Connection } from "./model";
import { Navigation } from "./navigation";
import { screens, useRoute } from "./routes";
import { Connected } from "./queries";
import { Concurrency } from "./concurrency";
import "./shell.scss";

interface ShellProps {
  connection: Connection;
  preferences: KeyValueStore;
}

const status = { pending: "Connecting…", connected: "Connected", disconnected: "Disconnected", error: "Connection error" };

function Indicator({ connection }: { connection: Connection }) {
  return (
    <output className="connection" data-state={connection.state}>
      {connection.state !== "connected" && <Unplug aria-hidden size={14} />}
      {connection.snapshot && (connection.state === "error" || connection.state === "disconnected") ? "Stale" : status[connection.state]}
    </output>
  );
}

function Content({ connection, preferences, memory }: ShellProps & { memory: ChatMemory }) {
  const { section, scope } = useRoute();
  const appearance = useAppearance(preferences);
  if (scope.agent) return <Watch agent={scope.agent} />;
  if (section.id === "settings") {
    return (
      <div className="settings">
        <Appearance {...appearance} />
        {connection.snapshot && <Concurrency data={connection.snapshot} />}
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
  if (section.id !== "chat" && connection.snapshot) return <Dashboard data={connection.snapshot} />;
  if (section.id === "chat" && connection.chat) return connection.chat;
  if (connection.snapshot) return <ChatWorkspace memory={memory} tickets={connection.snapshot.queue} />;
  return <Empty connection={connection} section={section} />;
}

function usePaneFocus(menu: boolean, ticket: string | undefined, view: string) {
  const root = useRef<HTMLDivElement>(null);
  const origin = useRef<HTMLAnchorElement | null>(null);
  const previous = useRef({ menu, ticket, view });
  useLayoutEffect(() => {
    const last = previous.current;
    previous.current = { menu, ticket, view };
    let target = "h1";
    if (menu) target = "nav [aria-current]";
    else if (ticket) target = "aside h2";
    else if (last.ticket && last.view === view && root.current) {
      const links = root.current.querySelectorAll<HTMLAnchorElement>("[data-ticket]");
      const trigger = origin.current?.isConnected ? origin.current
        : Array.from(links).find(link => link.dataset.ticket === last.ticket);
      origin.current = null;
      if (trigger) {
        trigger.focus({ preventScroll: true });
        return;
      }
    } else if (last.menu && last.view === view) target = ".menu-button";
    const element = root.current?.querySelector<HTMLElement>(target) ?? root.current?.querySelector("h1");
    element?.focus({ preventScroll: true });
  }, [menu, ticket, view]);
  function remember(event: React.MouseEvent) {
    if (event.target instanceof Element) origin.current = event.target.closest("a[data-ticket]");
  }
  return { root, remember };
}

function useReturn(scope: ReturnType<typeof useRoute>["scope"], showMenu: boolean, ticket?: string) {
  const router = useRouter();
  const close = useCallback(() => {
    // A direct link has no parent entry in this app's history.
    if (router.history.canGoBack()) router.history.back();
    else void router.navigate({ to: "/", search: { ...scope, ticket: showMenu ? ticket : undefined }, replace: true });
  }, [router, scope, showMenu, ticket]);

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

function focusKey(scope: ReturnType<typeof useRoute>["scope"]) {
  return scope.agent ?? scope.panel ?? scope.chat ?? scope.view;
}

export function Shell(props: ShellProps) {
  const { section, menu, ticket, scope, title } = useRoute();
  const desktop = !screens.useMatches("mobile", "down");
  const [collapsed, setCollapsed] = useState(false);
  const showMenu = !desktop && menu;
  const { connection } = props;
  const [memory] = useState(() => new ChatMemory());
  const [lastChat, select] = useState<string>();
  if (scope.chat && scope.chat !== lastChat) select(scope.chat);
  const view = section.id;
  const { root, remember } = usePaneFocus(showMenu, ticket, focusKey(scope));
  const positions = useRef(new Map<string, number>());
  // Detach before the mobile menu hides the pane. A hidden pane reads scrollTop as zero.
  const restore = useCallback((node: HTMLDivElement | null) => {
    if (!node) return undefined;
    node.scrollTop = positions.current.get(view) ?? 0;
    return () => { positions.current.set(view, node.scrollTop); };
  }, [view]);
  const close = useReturn(scope, showMenu, ticket);

  return (
    <Connected value={connection.state === "connected"}><div className="workspace">
      {connection.exposed && (
        <div className="exposure" role="alert">
          <strong>No login.</strong> Anyone who can reach this network listener has developer access.
        </div>
      )}
      <div className="shell" data-desktop={desktop} ref={root}>
        <Navigation lastChat={lastChat} connection={connection} current={view} hidden={!desktop && !menu} desktop={desktop}
          collapsed={collapsed} toggle={() => setCollapsed(!collapsed)} close={close} />
        <main onClickCapture={remember} hidden={showMenu || (!desktop && !!ticket)}>
          <header className="bar">
            {!desktop && (
              <Link to="/" search={{ ...scope, menu: "open" }} className="menu-button" aria-label="Open navigation">
                <Menu aria-hidden size={21} />
              </Link>
            )}
            <h1 tabIndex={-1}>{title}</h1>
            <Indicator connection={connection} />
          </header>
          <CommandProvider>
            <div className="scroll" key={view} ref={showMenu ? null : restore}>
              <Content {...props} memory={memory} />
            </div>
          </CommandProvider>
        </main>
        {ticket && !showMenu && (
          <aside aria-label="Ticket details">
            <header className="bar">
              <Button variant="ghost" onClick={close} aria-label={desktop ? "Close ticket" : "Back to work"}>
                {desktop ? <X aria-hidden size={20} /> : <><ArrowLeft aria-hidden size={18} />Back</>}
              </Button>
              <h2 tabIndex={-1}>Ticket #{ticket}</h2>
              <Indicator connection={connection} />
            </header>
            <div className="scroll detail" key={ticket}>
              <TicketDetail id={ticket} snapshot={connection.snapshot} />
            </div>
          </aside>
        )}
      </div>
    </div></Connected>
  );
}
