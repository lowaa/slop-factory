# Claude Code recordings

`api_failures.jsonl` is what `claude -p --output-format stream-json
--verbose` (2.1.356) wrote for each kind of API failure, one line per kind:
`{"case", "records"}`, the turn's `assistant` and `result` records. To record
it again, run it with `CLAUDE_CONFIG_DIR` set to an empty directory, a made-up
`ANTHROPIC_API_KEY`, `CLAUDE_CODE_MAX_RETRIES=1`, and `ANTHROPIC_BASE_URL`
set to:

| Case | Endpoint |
| --- | --- |
| `dns`, `refused` | a host that doesn't resolve, a port nothing listens on |
| `reset` | one that resets the connection once it has the request |
| `cut mid-reply` | one that closes a chunked HTTP/1.1 stream after some text |
| `unreadable reply` | the same stream over HTTP/1.0, whose end can't be told from a cut |
| `timeout` | one that never answers, with `API_TIMEOUT_MS=4000` |
| a status | one that answers it, with an API error as its body |
| `untrusted certificate` | one with a self-signed certificate |

Session and message ids are scrubbed to `00000000-0000-7000-8000-<n>`.

`commands_changed.jsonl` is a turn's `result`, then the status line that
followed it, as one session's stdout had them (2.1.356, 2026-12-23): Claude
Code re-sent its slash-command list to every session on the host at once,
with no message behind it and no turn. The `commands` list is cut to its
first two entries, the result to the fields the codec reads, and the ids
scrubbed.
