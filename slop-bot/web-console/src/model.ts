import type { ReactNode } from "react";
import type { GetDashboardResponse } from "../../webapi/gen/slopbot/web/v1/web_pb";

export interface Connection {
  exposed?: boolean;
  state: "pending" | "disconnected" | "error" | "connected";
  retry?: () => void;
  chat?: ReactNode;
  snapshot?: GetDashboardResponse;
}
