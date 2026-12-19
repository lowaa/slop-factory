import { StrictMode } from "react";
import { createRoot } from "react-dom/client";
import { createAppRouter, createRootRouteWithContext, RouterProvider } from "@slop-factory/router";
import { browserLocalStore } from "@slop-factory/storage";
import "./index.scss";
import { Shell } from "./shell";

const preferences = browserLocalStore();
const router = createAppRouter({
  context: {},
  routeTree: createRootRouteWithContext()({
    component: () => <Shell preferences={preferences} connection={{ state: "disconnected" }} />,
  }),
});

createRoot(document.getElementById("root")!).render(
  <StrictMode>
    <RouterProvider router={router} />
  </StrictMode>,
);
