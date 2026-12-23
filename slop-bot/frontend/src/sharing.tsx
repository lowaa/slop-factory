import { useContext, useState } from "react";
import { ConnectError } from "@connectrpc/connect";
import Button from "@slop-factory/ui/button";
import type { PreviewShareResponse } from "../../webapi/gen/slopbot/web/v1/management_pb";
import type { Share, Ticket } from "../../webapi/gen/slopbot/web/v1/web_pb";
import { Command } from "./command_form";
import { Connected, management } from "./queries";
import "./sharing.scss";

type Api = Pick<typeof management, "previewShare" | "shareTicket" | "unshareTicket">;

interface Fields {
  issue: string;
  privateRepo: boolean;
  preview?: PreviewShareResponse;
}

const nothing: Fields = { issue: "", privateRepo: false };
const request = (id: string, v: Fields) => ({ id, issue: BigInt(v.issue || 0), privateRepo: v.privateRepo });

export function SharedAs({ share }: { share?: Share }) {
  if (!share) return null;
  return (
    <p>
      {share.url.startsWith("https://")
        ? <>Shared as <a href={share.url} rel="noreferrer">{share.project} #{String(share.issue)}</a></>
        : <>Shared in {share.project}. Its issue is still to be made.</>}
      {share.elsewhere && " Another machine keeps it up to date."}
      {share.behind && " It isn’t up to date yet, and is tried again. The CLI says why."}
    </p>
  );
}

// Writes out the characters that don't show, so that what is approved is what
// is seen.
const visible = (text: string) =>
  text.replace(/[\p{C}\p{Z}]/gu, c => " \n\r\t".includes(c) ? c : `<U+${c.codePointAt(0)!.toString(16).toUpperCase().padStart(4, "0")}>`);

function Published({ preview: p }: { preview: PreviewShareResponse }) {
  return (
    <section className="share-preview" aria-label="What will be published">
      <p>
        {p.issue ? <>Shared as issue #{String(p.issue)} of {p.project}, “{visible(p.issueTitle)}”.</> : <>A new issue in {p.project}.</>}
        {" "}{p.private ? "Whoever can read this private repository can read it." : "Anyone can read it."}
      </p>
      {!p.issue && <><h5 className="share-title">{visible(p.title)}</h5><pre>{visible(p.body)}</pre></>}
      <h5>Status comment, edited as the ticket moves on</h5>
      <pre>{p.comment}</pre>
      {p.notes.map(note => <p key={note}>{note}</p>)}
    </section>
  );
}

function ShareFields({ id, value, set, api }: {
  id: string; value: Fields; set: (change: Partial<Fields>) => void; api: Api;
}) {
  const connected = useContext(Connected);
  const [error, setError] = useState("");
  const [loading, setLoading] = useState(false);
  async function show() {
    setLoading(true);
    setError("");
    try {
      set({ preview: await api.previewShare(request(id, value)) });
    } catch (cause) {
      setError(ConnectError.from(cause).rawMessage);
    } finally {
      setLoading(false);
    }
  }
  return (
    <>
      <p>
        Publishes this ticket’s title and description as a GitHub issue in its first repository. The issue then follows the
        ticket’s title and status. Comments stay here, and nothing on GitHub changes the ticket.
      </p>
      <fieldset disabled={loading}>
        <label>Existing issue number
          <input inputMode="numeric" pattern="[1-9][0-9]*" placeholder="Make a new issue" value={value.issue}
            onChange={e => set({ issue: e.target.value.trim(), preview: undefined })} />
        </label>
        <label><input type="checkbox" checked={value.privateRepo}
          onChange={e => set({ privateRepo: e.target.checked, preview: undefined })} />Share even if the repository is private</label>
      </fieldset>
      {value.preview ? <Published preview={value.preview} /> : (
        <Button disabled={loading || !connected || !/^([1-9]\d{0,9})?$/.test(value.issue)} onClick={() => void show()}>
          {loading ? "Checking…" : "Show what will be published"}
        </Button>
      )}
      {error && <p role="alert">{error}</p>}
    </>
  );
}

export function Sharing({ ticket, api = management }: { ticket: Ticket; api?: Api }) {
  const { id, version, share } = ticket;
  if (share) {
    return (
      <Command label="Share on GitHub · On" name={"unshare/" + id} revision={version} initial={{}} submit="Stop sharing"
        run={() => api.unshareTicket({ id })}>
        {() => <p>The issue stays on GitHub. Its status comment will say that it isn’t updated any more.</p>}
      </Command>
    );
  }
  return (
    <Command label="Share on GitHub · Off" name={"share/" + id} revision={version} initial={nothing} submit="Publish"
      ready={v => !!v.preview}
      run={v => api.shareTicket({ ...request(id, v), approval: v.preview?.approval })}>
      {(value, set) => <ShareFields id={id} value={value} set={set} api={api} />}
    </Command>
  );
}
