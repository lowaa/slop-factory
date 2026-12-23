import { useRef } from "react";
import Button from "@slop-factory/ui/button";
import { Camera, Paperclip } from "lucide-react";
import { Gallery } from "./gallery";
import type { Draft } from "./chat_draft";
import type { Input } from "./uploads";

export function Picker({ draft, disabled }: { draft: Draft; disabled: boolean }) {
  const picker = useRef<HTMLInputElement>(null);
  const camera = useRef<HTMLInputElement>(null);
  function select(input: HTMLInputElement) {
    if (input.files) draft.add(input.files);
    input.value = "";
  }
  return (
    <>
      <input ref={picker} hidden multiple type="file" aria-label="Choose files" onChange={e => select(e.currentTarget)} />
      <input ref={camera} hidden type="file" accept="image/*" capture="environment" aria-label="Camera" onChange={e => select(e.currentTarget)} />
      <Button variant="ghost" aria-label="Attach files" title="Choose files or photos, paste or drop" disabled={disabled} onClick={() => picker.current?.click()}>
        <Paperclip aria-hidden size={18} />
      </Button>
      <Button className="camera" variant="ghost" aria-label="Take photo" disabled={disabled} onClick={() => camera.current?.click()}>
        <Camera aria-hidden size={18} />
      </Button>
    </>
  );
}

export function Inputs({ draft, inputs, disabled }: { draft: Draft; inputs: Input[]; disabled: boolean }) {
  return (
    <ul className="inputs">
      {inputs.map(input => (
        <li key={input.key}>
          {"item" in input ? <span>{input.item.displayName} · {input.item.ticket ? "#" + input.item.ticket + " v" + input.item.revision : "My upload"}</span> : (
            <>
              <span>{input.file.name}</span>
              {input.error ? (
                <>
                  <span role="alert">{input.error}</span>
                  <Button size="sm" onClick={() => draft.retryUpload(input.key)}>Retry upload</Button>
                </>
              ) : (
                <>
                  <progress aria-label={input.file.name} max={100} value={input.percent} />
                  <Button size="sm" onClick={() => input.request.abort()}>Cancel upload</Button>
                </>
              )}
            </>
          )}
          {"item" in input && <Gallery selected={input.item} />}
          {("item" in input || input.error) && <Button size="sm" disabled={disabled} onClick={() => draft.remove(input.key)}>Remove</Button>}
        </li>
      ))}
    </ul>
  );
}
