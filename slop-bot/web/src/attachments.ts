import { api } from "./api";

async function dataBase64(file: File): Promise<string> {
  const bytes = new Uint8Array(await file.arrayBuffer());
  let binary = "";
  const chunk = 0x8000;
  for (let i = 0; i < bytes.length; i += chunk) {
    binary += String.fromCharCode(...bytes.subarray(i, i + chunk));
  }
  return btoa(binary);
}

async function uploadImage(file: File, ticket: string): Promise<string> {
  const name = file.name || "image";
  const attachment = await api.uploadAttachment({
    filename: name,
    content_type: file.type,
    data: await dataBase64(file),
    ...(ticket ? { ticket } : {}),
  });
  return `![${name}](${attachment.url})`;
}

function imageFiles(list: FileList | null | undefined): File[] {
  return Array.from(list ?? []).filter((file) => file.type.startsWith("image/"));
}

export interface ImageInput {
  // The ticket the images are for: they are deleted with it.
  ticket: () => string;
  insert: (markdown: string) => void;
  onError: (message: string) => void;
  // Called with 1 as a paste or drop starts to upload, and -1 when it's over.
  onUploading: (change: 1 | -1) => void;
}

async function attach(files: File[], input: ImageInput): Promise<void> {
  const ticket = input.ticket();
  input.onUploading(1);
  // One that fails doesn't take the others with it.
  const snippets = await Promise.all(
    files.map((file) =>
      uploadImage(file, ticket).catch((error: unknown) => {
        input.onError(error instanceof Error ? error.message : "Couldn't upload image");
        return "";
      }),
    ),
  );
  const markdown = snippets.filter(Boolean).join("\n");
  if (markdown) input.insert(markdown);
  input.onUploading(-1);
}

export function wireImageInput(el: HTMLElement, input: ImageInput): void {
  const take = (event: Event, list: FileList | null | undefined) => {
    const files = imageFiles(list);
    if (files.length === 0) return;
    event.preventDefault();
    void attach(files, input);
  };

  el.addEventListener("paste", (event) => take(event, event.clipboardData?.files));
  el.addEventListener("dragover", (event) => {
    if (event.dataTransfer?.types.includes("Files")) {
      event.preventDefault();
      event.dataTransfer.dropEffect = "copy";
    }
  });
  el.addEventListener("drop", (event) => take(event, event.dataTransfer?.files));
}

// Puts text where the cursor is, apart from what is before it.
export function insertAtCursor(el: HTMLInputElement | HTMLTextAreaElement, text: string, separator: string): void {
  const start = el.selectionStart ?? el.value.length;
  const end = el.selectionEnd ?? start;
  const before = el.value.slice(0, start);
  const gap = before && !before.endsWith(separator) ? separator : "";
  el.value = `${before}${gap}${text}${el.value.slice(end)}`;
  const cursor = start + gap.length + text.length;
  el.setSelectionRange(cursor, cursor);
  el.dispatchEvent(new Event("input", { bubbles: true }));
}
