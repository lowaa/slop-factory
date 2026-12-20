import { renameSync, symlinkSync, writeFileSync } from "node:fs";
import { join } from "node:path";
import { executable, type fixture } from "./fixture.ts";

export function terminalPeer(box: ReturnType<typeof fixture>) {
  const pi = join(box.home, "bin", "pi");
  symlinkSync(executable("stty"), join(box.home, "bin", "stty"));
  renameSync(pi, pi + "-rpc");
  writeFileSync(pi, `#!/bin/sh
if [ "$1" != "--session" ]; then exec "$0-rpc" "$@"; fi
[ -t 0 ] || exit 1
printf '\\033]52;c;d3Jvbmc=\\007\\033]8;;https://example.invalid\\007label\\033]8;;\\007\\033[6nReady\\n'
while IFS= read -r line; do
  printf 'Read %s (%s)\\n' "$line" "$(stty size)"
done
`, { mode: 0o700 });
}
