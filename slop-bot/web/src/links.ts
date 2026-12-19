import type { Ticket } from "./types";

// Links the API hands us, or the bare identifiers we can turn into GitHub
// URLs ourselves (repo + number).

export interface LinkInfo {
  href: string;
  label: string;
}

export function githubIssueLink(ticket: Ticket): LinkInfo | null {
  const issue = ticket.github_issue;
  if (!issue) return null;
  const href =
    issue.url ||
    (issue.repo && issue.number ? `https://github.com/${issue.repo}/issues/${issue.number}` : "");
  if (!href) return null;
  const label = issue.number ? `GitHub issue #${issue.number}` : "GitHub issue";
  return { href, label };
}

export function prLink(ticket: Ticket): LinkInfo | null {
  const fromReview = (ticket.reviews ?? []).find((r) => r.url);
  const pr = ticket.workflow?.pr;
  if (pr !== undefined && pr !== null && pr !== "") {
    if (typeof pr === "string" && /^https?:\/\//.test(pr)) {
      const num = pr.match(/\/pull\/(\d+)/)?.[1];
      return { href: pr, label: num ? `PR #${num}` : "PR" };
    }
    const num = typeof pr === "number" ? pr : Number(pr);
    const repo = ticket.repos?.[0] ?? ticket.github_issue?.repo;
    if (Number.isFinite(num) && num > 0 && repo) {
      return { href: `https://github.com/${repo}/pull/${num}`, label: `PR #${num}` };
    }
    if (fromReview?.url) return { href: fromReview.url, label: fromReview.number ? `PR #${fromReview.number}` : "PR" };
    return null;
  }
  if (fromReview?.url) {
    return { href: fromReview.url, label: fromReview.number ? `PR #${fromReview.number}` : "PR" };
  }
  return null;
}

export function githubIssueBadge(ticket: Ticket): string {
  const issue = ticket.github_issue;
  if (!issue) return "";
  return issue.number ? `GitHub #${issue.number}` : "GitHub issue";
}