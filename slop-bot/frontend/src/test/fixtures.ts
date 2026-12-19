import type { Ticket } from "../model";

export const tickets: Ticket[] = Array.from({ length: 60 }, (_, i) => ({
  id: String(i + 1),
  title: `Review sample component ${i + 1}`,
  detail: "Check the keyboard order and contrast of the navigation links.",
}));
