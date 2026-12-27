import { Retention } from "./retention";
import { CommandProvider } from "./commands";
import { useCallback, useEffect, useLayoutEffect, useRef, useState, type ReactNode } from "react";
import { Link, useRouter } from "@slop-factory/router";
import type { KeyValueStore } from "@slop-factory/storage";
import Button from "@slop-factory/ui/button";
import { ArrowLeft, CircleCheck, Menu, Unplug, X } from "lucide-react";
import { useAppearance } from "./theme";
import { Appearance } from "./appearance";
import { ChatWorkspace } from "./chat";
import { ChatMemory } from "./chat_draft";
import type { Desk } from "./voice/desk";
import type { CheckParts } from "./voice/setup_check/setup_check";
import { useVoiceReady } from "./voice/use_voice";
import { VoicePage } from "./voice/voice_page";
import type { VoiceAdmin } from "./voice_service/admin";
import { ServicePage } from "./voice_service/service_page";
import { Watch } from "./watch";
import { Dashboard } from "./dashboard";
import { TicketDetail } from "./ticket_detail";
import { Empty } from "./empty";
import { Exposure, ExposureMark } from "./exposure";
import { Banners } from "./host_banner";
import type { Connection } from "./model";
import { Navigation } from "./navigation";
import { screens, useRoute } from "./routes";
import { Connected } from "./queries";
import { Concurrency } from "./concurrency";
import { DeletionSafety } from "./deletion_safety";
import { WorkflowDefault } from "./workflow_default";
import { GitHubWords } from "./github_words";
import type { GetDashboardResponse as Snapshot } from "../../webapi/gen/slopbot/web/v1/web_pb";
import "./shell.scss";

interface ShellProps {
  connection: Connection;
  preferences: KeyValueStore;
  // None where this address has no Slop Voice.
  voice?: Desk;
  voiceCheck?: CheckParts;
  admin?: VoiceAdmin;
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

// On a phone the connection takes a tick beside the title, and only words when
// there is something wrong. They go below it, as "No login" has the rest of the bar.
function TitleAndConnection({ connection, children }: { connection: Connection; children: ReactNode }) {
  const connected = connection.state === "connected";
  const retrying = connection.snapshot && (connection.state === "error" || connection.state === "disconnected");
  return (
    <div className="title-and-connection">
      {children}
      <output data-state={connection.state} title={connected ? status.connected : undefined}>
        {connected ? <CircleCheck aria-hidden size={18} /> : <Unplug aria-hidden size={14} />}
        <span>{retrying ? "Reconnecting…" : status[connection.state]}</span>
      </output>
    </div>
  );
}

function ServiceSettings({ data }: { data: Snapshot }) {
  return (
    <>
      <Concurrency data={data} />
      <WorkflowDefault data={data} />
      <DeletionSafety data={data} />
      <GitHubWords data={data} />
      <Retention />
    </>
  );
}

function SettingsPage({ connection, admin, appearance }: Pick<ShellProps, "connection" | "admin"> & { appearance: ReturnType<typeof useAppearance> }) {
  return (
    <div className="settings">
      <Appearance {...appearance} />
      {connection.snapshot && <ServiceSettings data={connection.snapshot} />}
      {admin && (
        <>
          <h2>Slop Voice</h2>
          <p>Its health, configuration, models and graphics cards. It asks for an admin key.</p>
          <Link className="voice-link" to="/" search={{ view: "settings", panel: "voice" }}>Look after Slop Voice</Link>
        </>
      )}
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

function Content({ connection, preferences, voice, voiceCheck, admin, memory }: ShellProps & { memory: ChatMemory }) {
  const { section, scope } = useRoute();
  const appearance = useAppearance(preferences);
  if (scope.agent) return <Watch key={scope.agent} generation={connection.snapshot?.retentionGeneration} agent={scope.agent} active={!!connection.snapshot?.agents.some(a => a.id === scope.agent)} />;
  if (section.id === "settings") {
    if (scope.panel === "voice") return <ServicePage admin={admin} />;
    return <SettingsPage connection={connection} admin={admin} appearance={appearance} />;
  }
  if (section.id === "voice" && connection.snapshot) return <VoicePage desk={voice} check={voiceCheck} tickets={connection.snapshot.queue} />;
  if (section.id !== "chat" && connection.snapshot) return <Dashboard data={connection.snapshot} />;
  if (section.id === "chat" && connection.chat) return connection.chat;
  if (connection.snapshot) return <ChatWorkspace memory={memory} data={connection.snapshot} />;
  return <Empty connection={connection} section={section} />;
}

function ticketTrigger(root: HTMLElement, origin: HTMLAnchorElement | null, ticket: string) {
  const links = root.querySelectorAll<HTMLAnchorElement>("[data-ticket]");
  return origin?.isConnected ? origin : Array.from(links).find(link => link.dataset.ticket === ticket);
}

function focusPane(root: HTMLElement | null, view: string, item: string | undefined, fallback: string) {
  const target = view === "attention" && item?.startsWith("ask-") && document.getElementById(item);
  if (target && root?.contains(target)) {
    target.focus();
    target.scrollIntoView?.({ block: "start" });
    return;
  }
  const element = root?.querySelector<HTMLElement>(fallback) ?? root?.querySelector("h1");
  element?.focus({ preventScroll: true });
}

function usePaneFocus(menu: boolean, view: string, item?: string) {
  const { ticket, part } = useRoute();
  const root = useRef<HTMLDivElement>(null);
  const origin = useRef<HTMLAnchorElement | null>(null);
  const previous = useRef({ menu, ticket, view });
  useLayoutEffect(() => {
    const last = previous.current;
    previous.current = { menu, ticket, view };
    if (menu) return focusPane(root.current, view, undefined, "nav [aria-current]");
    if (ticket) {
      if (!part) focusPane(root.current, view, undefined, "aside h2");
      return;
    }
    if (last.ticket && last.view === view && root.current) {
      const trigger = ticketTrigger(root.current, origin.current, last.ticket);
      origin.current = null;
      if (trigger) {
        trigger.focus({ preventScroll: true });
        return;
      }
    }
    focusPane(root.current, view, item, last.menu && last.view === view ? ".menu-button" : "h1");
  }, [menu, ticket, view, part, item]);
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
      if (event.key === "Escape" && !event.defaultPrevented && !document.querySelector("dialog:modal")) close();
    };
    window.addEventListener("keydown", escape);
    return () => window.removeEventListener("keydown", escape);
  }, [showMenu, ticket, close]);

  return close;
}

function focusKey(scope: ReturnType<typeof useRoute>["scope"]) {
  return scope.agent ?? scope.panel ?? scope.chat ?? scope.view;
}

function useLastChat(scope: ReturnType<typeof useRoute>["scope"]) {
  const [lastChat, select] = useState<Pick<typeof scope, "chat" | "ask" | "subject">>();
  const { chat, ask, subject } = scope;
  if (chat && (chat !== lastChat?.chat || ask !== lastChat.ask || subject !== lastChat.subject)) {
    select({ chat, ask, subject });
  }
  return lastChat;
}

export function Shell(props: ShellProps) {
  const { section, menu, ticket, scope, title } = useRoute();
  const desktop = !screens.useMatches("mobile", "down");
  const [collapsed, setCollapsed] = useState(false);
  const showMenu = !desktop && menu;
  const { connection, voice } = props;
  const voiceReady = useVoiceReady(voice?.readiness);
  const [memory] = useState(() => new ChatMemory());
  const lastChat = useLastChat(scope);
  const view = section.id;
  const { root, remember } = usePaneFocus(showMenu, focusKey(scope), connection.snapshot && scope.item);
  const positions = useRef(new Map<string, number>());
  // Detach before the mobile menu hides the pane. A hidden pane reads scrollTop as zero.
  const restore = useCallback((node: HTMLDivElement | null) => {
    if (!node) return undefined;
    node.scrollTop = positions.current.get(view) ?? 0;
    return () => { positions.current.set(view, node.scrollTop); };
  }, [view]);
  const close = useReturn(scope, showMenu, ticket);
  const titled = (heading: ReactNode) => desktop
    ? <>{heading}<Indicator connection={connection} /></>
    : <><TitleAndConnection connection={connection}>{heading}</TitleAndConnection>{connection.exposed && <ExposureMark />}</>;

  return (
    <Connected value={connection.state === "connected"}><div className="workspace">
      {connection.exposed && <Exposure marked={!desktop} />}
      <div className="shell" data-desktop={desktop} ref={root}>
        <Navigation lastChat={lastChat} voice={voiceReady} connection={connection} current={view} hidden={!desktop && !menu} desktop={desktop}
          collapsed={collapsed} toggle={() => setCollapsed(!collapsed)} close={close} />
        <main onClickCapture={remember} hidden={showMenu || (!desktop && !!ticket)}>
          <header className="bar">
            {!desktop && (
              <Link to="/" search={{ ...scope, menu: "open" }} className="menu-button" aria-label="Open navigation">
                <Menu aria-hidden size={21} />
              </Link>
            )}
            {titled(<h1 tabIndex={-1}>{title}</h1>)}
          </header>
          <Banners snapshot={connection.snapshot} />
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
              {titled(<h2 tabIndex={-1}>Ticket #{ticket}</h2>)}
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
