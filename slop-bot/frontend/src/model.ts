import type { ReactNode } from "react";

export type Connection =
  | { state: "disconnected" | "error"; retry?: () => void }
  | { state: "connected"; chat?: ReactNode; tickets?: readonly Ticket[] };

export interface Ticket {
  id: string;
  title: string;
  detail: ReactNode;
}
