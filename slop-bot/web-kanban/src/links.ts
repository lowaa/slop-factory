import type { Ticket } from "./api";

// Links the API hands us, or the bare identifiers we can turn into GitHub
// URLs ourselves (repo + number).

export interface LinkInfo {
  href: string;
  label: string;
}

export function githubIssueLink(ticket: Ticket): LinkInfo | null {
  const issue = ticket.githubIssue;
  if (!issue) return null;
  const href =
    issue.url ||
    (issue.repo && issue.number ? `https://github.com/${issue.repo}/issues/${issue.number}` : "");
  if (!href) return null;
  const label = issue.number ? `GitHub issue #${issue.number}` : "GitHub issue";
  return { href, label };
}

function prRepoLabel(value: string): string {
  return value.replace(/\/+$/, "").split("/").pop() ?? "";
}

function prLabel(repo: string, number: number | string): string {
  return repo ? `${repo} #${number}` : `PR #${number}`;
}

export function prLabelFromUrl(url: string, fallbackNumber?: bigint): string {
  const match = /github\.com\/[^/]+\/([^/]+)\/pull\/(\d+)/i.exec(url);
  if (match) return prLabel(match[1], match[2]);
  return fallbackNumber ? `PR #${fallbackNumber}` : "PR";
}

export function prLink(ticket: Ticket): LinkInfo | null {
  const pr = ticket.workflow?.pr;
  if (pr) {
    if (/^https?:\/\//.test(pr)) return { href: pr, label: prLabelFromUrl(pr) };
    const num = Number(pr);
    const repo = ticket.repos[0] || ticket.githubIssue?.repo;
    if (num > 0 && repo) {
      return { href: `https://github.com/${repo}/pull/${num}`, label: prLabel(prRepoLabel(repo), num) };
    }
  }
  const review = ticket.reviews.find((r) => r.url);
  return review ? { href: review.url, label: prLabelFromUrl(review.url, review.number) } : null;
}

export function githubIssueBadge(ticket: Ticket): string {
  const issue = ticket.githubIssue;
  if (!issue) return "";
  return issue.number ? `GitHub #${issue.number}` : "GitHub issue";
}
