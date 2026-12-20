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

export async function uploadImages(files: File[]): Promise<string[]> {
  const snippets: string[] = [];
  for (const file of files) {
    if (!file.type.startsWith("image/")) continue;
    const attachment = await api.uploadAttachment({
      filename: file.name || "image",
      content_type: file.type,
      data: await dataBase64(file),
    });
    snippets.push(`![${file.name || "image"}](${attachment.url})`);
  }
  return snippets;
}

export function wireImageInput(
  el: HTMLInputElement | HTMLTextAreaElement,
  insert: (markdown: string) => void,
  onError: (message: string) => void,
): void {
  const imageFiles = (list: FileList | null | undefined): File[] =>
    Array.from(list ?? []).filter((file) => file.type.startsWith("image/"));

  const attach = (files: File[]) => {
    void uploadImages(files)
      .then((snippets) => {
        if (snippets.length > 0) insert(snippets.join("\n"));
      })
      .catch((error: unknown) => {
        onError(error instanceof Error ? error.message : "Couldn't upload image");
      });
  };

  el.addEventListener("paste", (event) => {
    const paste = event as ClipboardEvent;
    const files = imageFiles(paste.clipboardData?.files);
    if (files.length === 0) return;
    event.preventDefault();
    attach(files);
  });
  el.addEventListener("dragover", (event) => {
    const drag = event as DragEvent;
    if (drag.dataTransfer && Array.from(drag.dataTransfer.types).includes("Files")) {
      event.preventDefault();
      drag.dataTransfer.dropEffect = "copy";
    }
  });
  el.addEventListener("drop", (event) => {
    const drag = event as DragEvent;
    const files = imageFiles(drag.dataTransfer?.files);
    if (files.length === 0) return;
    event.preventDefault();
    attach(files);
  });
}
