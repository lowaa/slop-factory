import type { KeyValueStore } from "@slop-factory/storage";
import Button from "@slop-factory/ui/button";
import { useQuery } from "@tanstack/react-query";
import LoadingSpinner from "@slop-factory/ui/loading_spinner";
import { AppWindow, ArrowRight, Bot, CircleAlert, Columns3, LayoutDashboard, RotateCw, type LucideIcon } from "lucide-react";
import type { WebPage } from "../../webapi/gen/slopbot/web/v1/web_pb";
import { Exposure } from "./exposure";
import { pages } from "./pages";
import { useAppearance } from "./theme";
import "./landing.scss";

const icons: Record<string, LucideIcon> = { console: LayoutDashboard, kanban: Columns3 };

export type LandingState =
  | { state: "pending" }
  | { state: "error"; retry: () => void }
  | { state: "loaded"; pages: WebPage[] };

export function LandingApp({ preferences, exposed }: { preferences: KeyValueStore; exposed: boolean }) {
  useAppearance(preferences);
  const { data, isError, refetch } = useQuery(pages);
  const view: LandingState = data ? { state: "loaded", pages: data }
    : isError ? { state: "error", retry: () => void refetch() } : { state: "pending" };
  return <Landing view={view} exposed={exposed} />;
}

export function Landing({ view, exposed }: { view: LandingState; exposed: boolean }) {
  return (
    <div className="landing">
      {exposed && <Exposure />}
      <main>
        <header>
          <span className="brand"><Bot aria-hidden size={22} />Slop-bot</span>
          <h1>Choose a page</h1>
        </header>
        <Choices view={view} />
      </main>
    </div>
  );
}

function Choices({ view }: { view: LandingState }) {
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
        <p>No web page is enabled. Build the kanban and set <code>web.ui_dir</code> to it, or install a build with the console.</p>
      </output>
    );
  }
  return (
    <ul aria-label="Pages">
      {view.pages.map(page => {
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
