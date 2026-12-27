import { QueryClientProvider } from "@tanstack/react-query";
import { createCache } from "./queries";
import { StrictMode } from "react";
import { createRoot } from "react-dom/client";
import { createAppRouter, createRootRouteWithContext, RouterProvider } from "@slop-factory/router";
import { browserLocalStore } from "@slop-factory/storage";
import "./index.scss";
import { Shell } from "./shell";
import { useConnection } from "./connection";
import { useVoiceCheck, useVoiceDesk } from "./voice/use_voice";
import { useVoiceAdmin } from "./voice_service/use_admin";

const cache = createCache();
const preferences = browserLocalStore();
const router = createAppRouter({
  // The daemon serves the console here, and the landing page at /.
  basepath: "/manage",
  context: {},
  routeTree: createRootRouteWithContext()({
    component: function Workspace() {
      return <Shell preferences={preferences} connection={useConnection()} voice={useVoiceDesk(preferences)} voiceCheck={useVoiceCheck(preferences)} admin={useVoiceAdmin()} />;
    },
  }),
});

createRoot(document.getElementById("root")!).render(
  <StrictMode>
    <QueryClientProvider client={cache}><RouterProvider router={router} /></QueryClientProvider>
  </StrictMode>,
);

if (import.meta.env.PROD && window.isSecureContext && "serviceWorker" in navigator) {
  // The scope stays /, as it was when the console lived there, so an
  // installed app's registration updates in place.
  void navigator.serviceWorker.register("/worker.js", { scope: "/", updateViaCache: "none" })
    .catch(() => { /* Storage may be disabled. Online use still works. */ });
}
