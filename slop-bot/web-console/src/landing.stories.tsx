import type { Meta, StoryObj } from "@storybook/react-vite";
import { MemoryStore } from "@slop-factory/storage";
import { useState } from "react";
import { expect, fn } from "storybook/test";
import { Landing, type LandingState } from "./landing";
import { webPages } from "./test/fixtures";
import { useAppearance } from "./theme";

export default {
  title: "Workspace/Landing",
  parameters: {
    viewport: { options: { phone: { name: "Phone", styles: { width: "375px", height: "740px" } } } },
  },
} satisfies Meta;

const phone = { viewport: { value: "phone" } };

function Example({ view, dark, exposed = false, voice = false }: { view: LandingState; dark?: boolean; exposed?: boolean; voice?: boolean }) {
  const [store] = useState(() => {
    const preferences = new MemoryStore();
    if (dark) preferences.set("slop-bot.theme", "dark");
    return preferences;
  });
  useAppearance(store);
  return <Landing view={view} exposed={exposed} voice={voice} />;
}

export const Both: StoryObj = {
  render: () => <Example view={{ state: "loaded", pages: webPages }} />,
  play: async ({ canvas }) => {
    const links = canvas.getAllByRole("link");
    await expect(links.map(link => link.getAttribute("href"))).toEqual(["/manage/", "/kanban/"]);
    await expect(canvas.getByRole("link", { name: /Kanban.*See every ticket/ })).toBeVisible();
  },
};

export const DarkBoth: StoryObj = {
  render: () => <Example dark view={{ state: "loaded", pages: webPages }} />,
};

export const WithVoice: StoryObj = {
  render: () => <Example voice view={{ state: "loaded", pages: webPages }} />,
  play: async ({ canvas }) => {
    await expect(canvas.getByRole("link", { name: /Voice/ })).toHaveAttribute("href", "/manage/?view=voice");
  },
};

// The voice page is part of the console.
export const VoiceWithoutConsole: StoryObj = {
  render: () => <Example voice view={{ state: "loaded", pages: webPages.slice(1) }} />,
  play: async ({ canvas }) => {
    await expect(canvas.queryByRole("link", { name: /Voice/ })).toBeNull();
  },
};

export const MobileDarkWithVoice: StoryObj = {
  globals: phone,
  render: () => <Example dark voice view={{ state: "loaded", pages: webPages }} />,
};
export const MobileBoth: StoryObj = { ...Both, globals: phone };
export const MobileDarkBoth: StoryObj = { ...DarkBoth, globals: phone };

export const Neither: StoryObj = {
  render: () => <Example view={{ state: "loaded", pages: [] }} />,
  play: async ({ canvas }) => {
    await expect(canvas.getByRole("status")).toHaveTextContent("No web page is enabled");
    await expect(canvas.queryAllByRole("link")).toEqual([]);
  },
};

const retry = fn();

export const Unreachable: StoryObj = {
  render: () => <Example dark view={{ state: "error", retry }} />,
  play: async ({ canvas, userEvent }) => {
    await userEvent.click(canvas.getByRole("button", { name: "Try again" }));
    await expect(retry).toHaveBeenCalled();
  },
};

export const Loading: StoryObj = {
  render: () => <Example view={{ state: "pending" }} />,
};

export const MobileNetworkListener: StoryObj = {
  globals: phone,
  render: () => <Example exposed view={{ state: "loaded", pages: webPages }} />,
};
