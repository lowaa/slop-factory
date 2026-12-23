import type { GetDashboardResponse as Snapshot, GitHubCommentAuthors } from "../../webapi/gen/slopbot/web/v1/web_pb";
import "./github_words.scss";

function heard(list: GitHubCommentAuthors) {
  if (!list.set) return "GitHub's owners, members and collaborators";
  if (!list.logins.length) return "Nobody";
  return list.logins.join(", ");
}

const sources: Record<string, string> = { file: "config file", default: "default" };

// Read-only: what agents may read is the user's to decide, in the config
// file, so nothing on a page an agent's browser could reach changes it.
export function GitHubWords({ data }: { data: Snapshot }) {
  if (!data.githubCommentAuthors.length) return null;
  return (
    <>
      <h2>Whose GitHub words reach agents</h2>
      <p>Agents read what these people write on GitHub, as information to weigh. Anyone else's comment reaches them only as a note that someone wrote there. Nobody's words can answer a question, approve a merge or start an agent.</p>
      <dl className="github-words">
        {data.githubCommentAuthors.map(list => (
          <div key={list.key}>
            <dt>{list.repo ? "Repo " + list.repo : "All repos"}</dt>
            <dd>{heard(list)} <small>· {sources[list.source] ?? list.source}</small></dd>
          </div>
        ))}
      </dl>
      <p>Only you can change this: edit <code>web.github_comment_authors</code> or a repo's <code>github_comment_authors</code> in the config file, then run <code>slop-bot config reload</code>.</p>
    </>
  );
}
