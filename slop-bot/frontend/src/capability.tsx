import type { ChatHarness } from "../../webapi/gen/slopbot/web/v1/chat_pb";

export function Capability({ harness }: { harness?: ChatHarness }) {
  if (!harness) return <small>File support unknown. Check the delivery receipt.</small>;
  return (
    <small>
      {harness.nativeImages && "Native PNG, JPEG and WebP up to 4 MiB. "}
      {harness.toolFiles ? "Other files need tools and permission to read staged copies."
        : harness.nativeImages ? "Other formats unsupported." : "Unsupported. No file content will be sent."}
    </small>
  );
}
