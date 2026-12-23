import { useLayoutEffect, useRef, useState } from "react";
import { createPortal } from "react-dom";
import { useInfiniteQuery, useQuery, useQueryClient } from "@tanstack/react-query";
import Button from "@slop-factory/ui/button";
import { Download, Files } from "lucide-react";
import type { ArtifactRef, Chat } from "../../webapi/gen/slopbot/web/v1/chat_pb";
import type { Media } from "../../webapi/gen/slopbot/web/v1/media_pb";
import { chatOptions, timeoutMs } from "./chat_api";
import type { Draft } from "./chat_draft";
import { Command } from "./command_form";
import { Capability } from "./capability";
import { mediaUrl } from "./preview_data";
import { Preview } from "./preview";
import { client, dashboard, media } from "./queries";
import { reference } from "./uploads";
import "./gallery.scss";

interface Props {
  ticket?: string;
  chat?: Chat;
  draft?: Draft;
  artifact?: ArtifactRef;
  selected?: Media;
}

function Recipient({ item }: { item: Media }) {
  const { data } = useQuery(dashboard);
  const options = useQuery(chatOptions);
  const [agent, select] = useState(item.agent);
  const worker = data?.agents.find(a => a.id === agent && (!item.ticket || a.ticket === item.ticket));
  const harness = options.data?.harnesses.find(h => h.name === worker?.spec?.harness);
  const cache = useQueryClient();
  const name = "file-" + item.id + "-" + agent;
  const receipt = useQuery<string>({ queryKey: ["receipt", name], enabled: false });
  return (
    <>
      {!item.ticket && (
        <label>Send a copy to
          <select value={agent} onChange={e => select(e.target.value)}>
            <option value="">Choose worker</option>
            {agent && !worker && <option value={agent}>{agent} · unavailable</option>}
            {data?.agents.map(a => <option key={a.id} value={a.id}>#{a.ticket} · {a.id}</option>)}
          </select>
        </label>
      )}
      {agent && !worker && <small>Worker {agent} unavailable. Delivery may fail.</small>}
      {agent && (
        <Command key={name} name={name} label={item.ticket ? "Give feedback" : "Message worker"}
          initial={{ text: "" }} repeatable submit="Send to worker"
          run={async ({ text }, requestId) => {
            cache.setQueryData(["receipt", name], "");
            const result = await client.sendMessage({ agent, requestId, text, artifacts: [reference(item)] }, { timeoutMs });
            cache.setQueryData(["receipt", name], result.artifacts[0]?.delivery || "unknown");
          }}>
          {({ text }, edit) => <>
            <strong>{item.displayName} · v{String(item.revision)} → {agent}</strong>
            <Capability harness={harness} />
            <label>Worker message
              <textarea rows={3} value={text} onChange={e => edit({ text: e.target.value })} required={!!item.ticket} />
            </label>
          </>}
        </Command>
      )}
      {receipt.data && <output>Accepted for {agent} · {receipt.data}{receipt.data === "unsupported" && " · no file content sent"}</output>}
    </>
  );
}

function Owner({ item }: { item: Media }) {
  return <small>
    {item.ticket ? "#" + item.ticket + " · " + item.repo + " · " + item.agent : "My upload"}
    {" · "}{Number(item.size).toLocaleString()} bytes · {new Date(Number(item.createdMs)).toLocaleString()}
  </small>;
}

function Detail({ item, draft, close }: { item: Media; draft?: Draft; close: () => void }) {
  const [error, setError] = useState(false);
  return (
    <>
      <h3>{item.displayName} · v{String(item.revision)}</h3>
      <Owner item={item} />
      <small>Revision {item.id}</small>
      <div className="file-actions">
        <a download href={mediaUrl(item, "download")}><Download aria-hidden size={17} />Download</a>
        {draft && <Button onClick={() => {
          if (draft.attach(item)) close();
          else setError(true);
        }}>Attach to chat</Button>}
      </div>
      {error && <p role="alert">Already attached, draft full or message sending.</p>}
      <div className="file-preview"><Preview item={item} /></div>
      <Recipient item={item} />
    </>
  );
}

function Listing({ ticket, select, repository }: { ticket: string; select: (item: Media) => void; repository?: string }) {
  const query = useInfiniteQuery({
    queryKey: ["media", ticket], initialPageParam: "", gcTime: 0,
    queryFn: ({ pageParam, signal }) => media.listMedia({ ticket, afterId: pageParam }, { signal }),
    getNextPageParam: page => page.nextAfterId || undefined,
  });
  const items = query.data?.pages.flatMap(page => page.items).filter(item => !ticket || !repository || item.repo === repository);
  return <>
    {query.isPending && <output>Loading files…</output>}
    {query.isError && <p role="alert">Couldn’t load files.</p>}
    <Button size="sm" disabled={query.isFetching} onClick={() => void query.refetch()}>Refresh files</Button>
    {!items?.length && query.isSuccess && <p>No matching files on this page.</p>}
    <ul>
      {items?.map(item => (
        <li key={item.id}>
          <button type="button" onClick={() => select(item)}>
            <strong>{item.displayName} · v{String(item.revision)}</strong>
            <Owner item={item} />
          </button>
        </li>
      ))}
    </ul>
    {query.hasNextPage && <Button disabled={query.isFetching} onClick={() => void query.fetchNextPage()}>More files</Button>}
  </>;
}

function Library({ chat, ticket, select }: Props & { select: (item: Media) => void }) {
  const { data } = useQuery(dashboard);
  const scope = chat?.scope;
  const fixed = scope?.kind === "ticket" ? scope.target : ticket;
  const [source, change] = useState(fixed ?? "");
  const repository = scope?.kind === "repository" ? scope.target : undefined;
  const choices = data ? [...data.queue, ...data.recentCompletions].filter(t => !repository || t.repos.includes(repository)) : [];
  return <>
    {chat && <label>Browse files
      <select value={source} onChange={e => change(e.target.value)}>
        <option value="">My uploads</option>
        {!fixed && source && !choices.some(t => t.id === source) && <option value={source}>Ticket #{source}</option>}
        {fixed ? <option value={fixed}>Ticket #{fixed}</option> :
          choices.map(t => <option value={t.id} key={t.id}>#{t.id} · {t.title}</option>)}
      </select>
    </label>}
    <Listing ticket={source} select={select} repository={repository} />
  </>;
}

function Saved({ artifact, close }: { artifact: ArtifactRef; close: () => void }) {
  const { ticket, revisionId: id } = artifact;
  const query = useQuery({
    queryKey: ["media-item", ticket, id], gcTime: 0,
    queryFn: ({ signal }) => media.getMedia({ ticket, id }, { signal }),
  });
  if (query.isPending) return <output>Loading file…</output>;
  if (!query.data?.item) return <p role="alert">File unavailable. <Button onClick={() => void query.refetch()}>Retry</Button></p>;
  return <Detail item={query.data.item} close={close} />;
}

function Browser(props: Props & { close: () => void }) {
  const dialog = useRef<HTMLDialogElement>(null);
  const previous = useRef<HTMLElement | null>(null);
  const [item, setItem] = useState<Media>();
  const { selected, artifact, close } = props;
  useLayoutEffect(() => {
    const node = dialog.current!;
    node.showModal();
    return () => node.close();
  }, []);
  useLayoutEffect(() => {
    if (item) dialog.current?.querySelector("button")?.focus();
    else previous.current?.focus();
  }, [item]);
  function back() {
    if (item) setItem(undefined);
    else close();
  }
  return createPortal(
    <dialog className="gallery" aria-label="Files" ref={dialog} onCancel={e => { e.preventDefault(); back(); }}>
      <div className="file-actions">
        {item && <Button onClick={back}>Back to files</Button>}
        <Button onClick={close}>Close</Button>
      </div>
      {selected ? <Detail item={selected} close={close} /> : artifact ? <Saved artifact={artifact} close={close} /> : <>
        <div hidden={!!item}>
          <Library {...props} select={file => {
            previous.current = document.activeElement instanceof HTMLElement ? document.activeElement : null;
            setItem(file);
          }} />
        </div>
        {item && <Detail item={item} close={close} draft={props.draft} />}
      </>}
    </dialog>, document.body,
  );
}

export function Gallery(props: Props) {
  const [open, setOpen] = useState(false);
  const ref = props.artifact;
  const title = props.selected ? "Review or share" : ref ? "File " + ref.revisionId.slice(0, 8) + " · " + ref.delivery : props.ticket ? "Results" : "Files";
  return <>
    <Button size="sm" aria-haspopup="dialog" onClick={() => setOpen(true)}><Files size={16} aria-hidden />{title}</Button>
    {open && <Browser {...props} close={() => setOpen(false)} />}
  </>;
}
