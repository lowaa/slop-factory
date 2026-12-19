import { StrictMode } from "react";
import { createRoot } from "react-dom/client";
import { createAppRouter, createRootRouteWithContext, RouterProvider } from "@slop-factory/router";
import { browserLocalStore } from "@slop-factory/storage";
import "./index.scss";
import { Shell } from "./shell";
import { useConnection } from "./connection";

const preferences = browserLocalStore();
const router = createAppRouter({
  context: {},
  routeTree: createRootRouteWithContext()({
    component: function Workspace() {
      return <Shell preferences={preferences} connection={useConnection()} />;
    },
  }),
});

createRoot(document.getElementById("root")!).render(
  <StrictMode>
    <RouterProvider router={router} />
  </StrictMode>,
);

if (import.meta.env.PROD && window.isSecureContext && "serviceWorker" in navigator) {
  void navigator.serviceWorker.register("/worker.js", { updateViaCache: "none" })
    .catch(() => { /* Storage may be disabled. Online use still works. */ });
}
