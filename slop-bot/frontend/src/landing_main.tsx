import { QueryClientProvider } from "@tanstack/react-query";
import { StrictMode } from "react";
import { createRoot } from "react-dom/client";
import { browserLocalStore } from "@slop-factory/storage";
import "./index.scss";
import { LandingApp } from "./landing";
import { createCache } from "./queries";

createRoot(document.getElementById("root")!).render(
  <StrictMode>
    <QueryClientProvider client={createCache()}>
      <LandingApp preferences={browserLocalStore()} exposed={document.documentElement.dataset.exposed === "true"} />
    </QueryClientProvider>
  </StrictMode>,
);
