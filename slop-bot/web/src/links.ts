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

function prRepoLabel(value: string | undefined): string {
  if (!value) return "";
  return value.replace(/\/+$/, "").split("/").pop() ?? "";
}

function prLabel(repo: string, number: number | string | undefined): string {
  if (number === undefined || number === null || number === "") return "PR";
  return repo ? `${repo} #${number}` : `PR #${number}`;
}

export function prLabelFromUrl(url: string, fallbackNumber?: number): string {
  const match = /github\.com\/[^/]+\/([^/]+)\/pull\/(\d+)/i.exec(url);
  if (match) return prLabel(match[1], match[2]);
  return fallbackNumber ? `PR #${fallbackNumber}` : "PR";
}

export function prLink(ticket: Ticket): LinkInfo | null {
  const fromReview = (ticket.reviews ?? []).find((r) => r.url);
  const pr = ticket.workflow?.pr;
  if (pr !== undefined && pr !== null && pr !== "") {
    if (typeof pr === "string" && /^https?:\/\//.test(pr)) {
      return { href: pr, label: prLabelFromUrl(pr) };
    }
    const num = typeof pr === "number" ? pr : Number(pr);
    const repo = ticket.repos?.[0] ?? ticket.github_issue?.repo;
    if (Number.isFinite(num) && num > 0 && repo) {
      return { href: `https://github.com/${repo}/pull/${num}`, label: prLabel(prRepoLabel(repo), num) };
    }
    if (fromReview?.url) return { href: fromReview.url, label: prLabelFromUrl(fromReview.url, fromReview.number) };
    return null;
  }
  if (fromReview?.url) {
    return { href: fromReview.url, label: prLabelFromUrl(fromReview.url, fromReview.number) };
  }
  return null;
}

export function githubIssueBadge(ticket: Ticket): string {
  const issue = ticket.github_issue;
  if (!issue) return "";
  return issue.number ? `GitHub #${issue.number}` : "GitHub issue";
}