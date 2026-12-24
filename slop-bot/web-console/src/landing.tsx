import type { KeyValueStore } from "@slop-factory/storage";
import Button from "@slop-factory/ui/button";
import { useQuery } from "@tanstack/react-query";
import LoadingSpinner from "@slop-factory/ui/loading_spinner";
import { AppWindow, ArrowRight, Bot, CircleAlert, Columns3, LayoutDashboard, Mic, RotateCw, type LucideIcon } from "lucide-react";
import type { WebPage } from "../../webapi/gen/slopbot/web/v1/web_pb";
import { Exposure } from "./exposure";
import { pages } from "./pages";
import { useAppearance } from "./theme";
import { useVoiceReady, useVoiceWatch } from "./voice/use_voice";
import "./landing.scss";

const icons: Record<string, LucideIcon> = { console: LayoutDashboard, kanban: Columns3, voice: Mic };

// A section of the console, offered here because it is what a phone is
// reached for. It isn't one of the daemon's pages, so it never keeps / from
// going straight to the only one.
const voicePage = { id: "voice", name: "Voice", summary: "Talk to an agent and hear its reply", path: "/manage/?view=voice" };

export type LandingState =
  | { state: "pending" }
  | { state: "error"; retry: () => void }
  | { state: "loaded"; pages: WebPage[] };

export function LandingApp({ preferences, exposed }: { preferences: KeyValueStore; exposed: boolean }) {
  useAppearance(preferences);
  const { data, isError, refetch } = useQuery(pages);
  const voice = useVoiceReady(useVoiceWatch());
  const view: LandingState = data ? { state: "loaded", pages: data }
    : isError ? { state: "error", retry: () => void refetch() } : { state: "pending" };
  return <Landing view={view} exposed={exposed} voice={voice} />;
}

export function Landing({ view, exposed, voice }: { view: LandingState; exposed: boolean; voice: boolean }) {
  return (
    <div className="landing">
      {exposed && <Exposure />}
      <main>
        <header>
          <span className="brand"><Bot aria-hidden size={22} />Slop-bot</span>
          <h1>Choose a page</h1>
        </header>
        <Choices view={view} voice={voice} />
      </main>
    </div>
  );
}

function Choices({ view, voice }: { view: LandingState; voice: boolean }) {
  if (view.state === "pending") return <LoadingSpinner />;
  if (view.state === "error") {
    return (
      <div className="notice" role="alert">
        <CircleAlert aria-hidden size={28} />
        <p>Couldn’t ask the Slop-bot service which pages it has.</p>
        <Button variant="primary" onClick={view.retry}><RotateCw aria-hidden size={16} />Try again</Button>
      </div>
    );
  }
  if (view.pages.length === 0) {
    return (
      <output className="notice">
        <p>No web page is enabled. Install a build with the web pages, or set <code>web.ui_dir</code> to a build of the kanban.</p>
      </output>
    );
  }
  const choices = [...view.pages, ...(voice && view.pages.some(({ id }) => id === "console") ? [voicePage] : [])];
  return (
    <ul aria-label="Pages">
      {choices.map(page => {
        const Icon = icons[page.id] ?? AppWindow;
        return (
          <li key={page.id}>
            <a href={page.path}>
              <Icon aria-hidden size={28} />
              <span>
                <strong>{page.name}</strong>
                <span>{page.summary}</span>
              </span>
              <ArrowRight aria-hidden size={20} />
            </a>
          </li>
        );
      })}
    </ul>
  );
}
