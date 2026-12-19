import type { ReactNode } from "react";

export type Connection = { exposed?: boolean } & (
  | { state: "disconnected" | "error"; retry?: () => void }
  | { state: "connected"; chat?: ReactNode; tickets?: readonly Ticket[] }
);

export interface Ticket {
  id: string;
  title: string;
  detail: ReactNode;
}
