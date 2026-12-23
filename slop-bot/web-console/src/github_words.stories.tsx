import { create } from "@bufbuild/protobuf";
import type { Meta, StoryObj } from "@storybook/react-vite";
import { expect } from "storybook/test";
import { GetDashboardResponseSchema } from "../../webapi/gen/slopbot/web/v1/web_pb";
import { Example } from "./test/example";

export default { title: "Workspace/GitHub words" } satisfies Meta;

const lists = create(GetDashboardResponseSchema, { githubCommentAuthors: [
  { key: "web.github_comment_authors", set: true, logins: ["ada", "bea"], source: "file" },
  { key: "repos[quiet].github_comment_authors", repo: "quiet", set: true, source: "file" },
] });

export const Lists: StoryObj = {
  render: () => <Example path="/?view=settings" initial={{ state: "connected", snapshot: lists }} />,
  play: async ({ canvas }) => {
    await expect(await canvas.findByRole("heading", { name: "Whose GitHub words reach agents" })).toBeVisible();
    await expect(canvas.getByText("All repos").nextElementSibling).toHaveTextContent("ada, bea · config file");
    await expect(canvas.getByText("Repo quiet").nextElementSibling).toHaveTextContent("Nobody · config file");
    await expect(canvas.queryByRole("button", { name: /GitHub/ })).toBeNull();
  },
};

const unset = create(GetDashboardResponseSchema, { githubCommentAuthors: [
  { key: "web.github_comment_authors", source: "default" },
] });

export const GitHubsRoles: StoryObj = {
  render: () => <Example dark path="/?view=settings" initial={{ state: "connected", snapshot: unset }} />,
  play: async ({ canvas }) => {
    await expect((await canvas.findByText("All repos")).nextElementSibling).toHaveTextContent("GitHub's owners, members and collaborators · default");
  },
};
