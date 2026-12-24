import { expect, it } from "vitest";
import { render, screen } from "@testing-library/react";
import LevelMeter from "./level_meter";

const lit = () => screen.getByRole("meter", { name: "Microphone level" }).querySelectorAll("[data-lit=true]").length;

it("lights as many of its bars as it is loud", () => {
  const { rerender } = render(<LevelMeter label="Microphone level" level={0} />);
  expect(lit()).toBe(0);
  rerender(<LevelMeter label="Microphone level" level={0.5} />);
  expect(lit()).toBe(6);
  expect(screen.getByRole("meter")).toHaveAttribute("aria-valuenow", "50");
  rerender(<LevelMeter label="Microphone level" level={7} />);
  expect(lit()).toBe(12);
  expect(screen.getByRole("meter")).toHaveAttribute("aria-valuenow", "100");
});
