# DroidMCP Usage Guide

A complete, tool-by-tool reference for operating the DroidMCP servers: how the
transport works, every environment variable, every tool with its exact
parameters and defaults, the JSON each one returns, and end-to-end recipes.

For first-time setup on a device see [`setup-termux.md`](setup-termux.md); for
the threat model and the production checklist see [`security.md`](security.md).
Versión en español: [`usage.es.md`](usage.es.md).

## Contents

- [How the servers work](#how-the-servers-work)
- [Quick start](#quick-start)
- [Configuration reference](#configuration-reference)
- [Talking to a server](#talking-to-a-server)
- [Tool reference](#tool-reference)
  - [mcp-filesystem](#mcp-filesystem)
  - [mcp-github](#mcp-github)
  - [mcp-scraper](#mcp-scraper)
  - [mcp-termux](#mcp-termux)
  - [mcp-network](#mcp-network)
  - [mcp-clipboard](#mcp-clipboard)
  - [mcp-media](#mcp-media)
  - [mcp-sqlite](#mcp-sqlite)
  - [mcp-sensors](#mcp-sensors)
  - [mcp-notifications](#mcp-notifications)
  - [mcp-contacts](#mcp-contacts)
  - [mcp-sms](#mcp-sms)
  - [mcp-llm-proxy](#mcp-llm-proxy)
  - [mcp-automation](#mcp-automation)
  - [mcp-calendar](#mcp-calendar)
- [Recipes](#recipes)
- [Troubleshooting](#troubleshooting)

---

## How the servers work

Every DroidMCP binary is a single MCP server. By default it speaks the Model
Context Protocol over HTTP — Streamable HTTP at `/mcp`, plus the older HTTP+SSE
transport at `/sse` for clients that have not moved on — and with
`DROIDMCP_TRANSPORT=stdio` it speaks it over stdin/stdout instead (see
[Talking to a server](#talking-to-a-server)). They all share the same core, so
the operational behavior below is identical across servers.

**Loopback-only listener.** The listener always binds to `127.0.0.1:<port>` —
never `0.0.0.0`. A server is therefore unreachable from other devices by
default. To expose one deliberately you must put a reverse proxy (or an SSH /
`adb` port-forward) in front of it, at which point authentication and TLS stop
being optional. See [`security.md`](security.md).

**Endpoints.** Each server exposes these routes on its HTTP listener:

| Route | Auth | Purpose |
|-------|------|---------|
| `POST /mcp` | required when a key is set | Streamable HTTP. Carries every JSON-RPC message; the reply comes back on the same response. The `initialize` reply sets an `Mcp-Session-Id` header that the client sends on later requests. `GET /mcp` opens an optional stream for server-initiated messages and `DELETE /mcp` ends the session. |
| `GET /sse` | required when a key is set | Legacy SSE transport. Opens the long-lived SSE stream. The server replies with an `endpoint` event telling the client where to POST messages. |
| `POST /message` | required when a key is set | Carries JSON-RPC tool calls for an established session. The client learns the exact URL from the `endpoint` event. |
| `GET /healthz` | never | Liveness probe. Always `200`, always unauthenticated. |

**Health check.** `/healthz` returns a small JSON document and bypasses auth so
a supervisor can probe it without holding the key:

```json
{"status":"ok","server":"mcp-filesystem","version":"v0.4.2"}
```

`version` is the git tag for a release, the `git describe` of the checkout for
`make build` (e.g. `v0.4.0-3-g1a2b3c4`), and `dev` for a plain `go build`.

**Authentication.** When a key is configured, every request except `/healthz`
must send it in the `X-DroidMCP-Key` header. The comparison is constant-time.
The key is resolved per server: `DROIDMCP_<SERVER>_KEY` is checked first (for
example `DROIDMCP_TERMUX_KEY`), then the global `DROIDMCP_API_KEY`. With no key
set, the low-privilege servers run in **dev mode** — they accept every request
and log `auth=disabled` at startup. `mcp-filesystem`, `mcp-termux`, `mcp-media`,
`mcp-sqlite`, `mcp-github`, `mcp-sms`, and `mcp-automation` have no dev mode: they
refuse to start without a key. Over stdio there is no listener for a key to
guard — only the process that launched the server can talk to it — so no key is
needed or checked there, for any server.

**Host binding.** The listener is bound to `127.0.0.1`, and every request's
`Host` header must name a loopback destination (`localhost`, `127.0.0.1`, `::1`)
or a hostname in `DROIDMCP_ALLOWED_HOSTS`. Anything else gets `403`, so a
malicious web page cannot reach a dev-mode server through DNS rebinding. When a
browser sends an `Origin` header, it must pass the same check (MCP clients
outside a browser send none). Set
`DROIDMCP_ALLOWED_HOSTS` (comma-separated, no port) when a reverse proxy or
port-forward fronts the server under another hostname.

**Rate limits.** `DROIDMCP_<SERVER>_RATE_LIMITS` caps how often each tool — or,
with `*`, the server as a whole — may be called, over any transport. A call over
the limit is not run; it returns an error result such as `rate limit: "send_sms"
allows 10 calls per hour; retry in 41m12s`, so an agent can wait instead of
looping. The only built-in limits are on the tools that send SMS (`send_sms`,
`termux_sms_send`: 10 per hour), since those messages are billable and cannot be
recalled. Every call that reaches the tool counts, whether it succeeds or not.

**TLS.** Set both `DROIDMCP_TLS_CERT` and `DROIDMCP_TLS_KEY` to PEM files and the
server serves HTTPS and adds an HSTS header. If only one is set, it falls back
to plain HTTP. Response headers `Cache-Control: no-store` and
`X-Content-Type-Options: nosniff` are always sent.

**Timeouts and shutdown.** The read-header timeout is 10s and the idle timeout
is 120s; there is no write timeout because SSE streams are long-lived. On
`SIGINT` or `SIGTERM` the server drains in-flight connections for up to 10s
before exiting, so `Ctrl+C` is a clean stop.

**Logging.** Logs go to stderr. `DROIDMCP_LOG_LEVEL` is one of `debug`, `info`,
`warn`, `error` (default `info`); `DROIDMCP_LOG_FORMAT=json` switches from text
to structured logs. One `http` line is written per request (deferred until the
stream closes for SSE). Sensitive attribute keys (`token`, `secret`, `password`,
`api_key`, `authorization`, `key`) are replaced with `[REDACTED]`, and the
`X-DroidMCP-Key` header is never logged.

**DNS on Android.** Android has no `/etc/resolv.conf`, which is where a Go
binary built without cgo — every release binary — looks for DNS servers. When
it is missing, the servers use the nameservers in Termux's
`$PREFIX/etc/resolv.conf` and log `DNS: no /etc/resolv.conf, using Termux's
nameservers` at startup. Those are public resolvers, not your network's, so a
LAN name such as `desktop.lan` does not resolve: use its IP address (for example
in `DROIDMCP_OLLAMA_HOST`), or list your router in that file. A binary built in
Termux with cgo uses Android's own resolver instead.

---

## Quick start

Build the binaries (full instructions in [`setup-termux.md`](setup-termux.md)):

```bash
git clone https://github.com/kahz12/DroidMCP
cd DroidMCP
make build          # binaries land in bin/
```

Run one server. The filesystem server needs both a root and a key, so it is the
most involved; the rest follow the same shape:

```bash
export DROIDMCP_PORT=3000
export DROIDMCP_ROOT=/storage/emulated/0/Documents
export DROIDMCP_API_KEY="$(openssl rand -base64 32)"
./bin/droidmcp-filesystem
```

Confirm it is alive from a second shell:

```bash
curl -fsS http://localhost:3000/healthz
# {"status":"ok","server":"mcp-filesystem","version":"v0.4.2"}
```

Then point an MCP client at `http://localhost:3000/mcp` with the key in the
`X-DroidMCP-Key` header (see [Talking to a server](#talking-to-a-server)).

**Running several at once.** Every server has its own default port, so they can
run side by side without setting `DROIDMCP_PORT`; set it only to move one. In
Termux, `tmux` gives every server a pane, and `Termux:Boot` can export the
variables and exec the binaries at device boot. The defaults:

| Server | Default port | Binary |
|--------|:---:|--------|
| filesystem | `3000` | `droidmcp-filesystem` |
| github | `3001` | `droidmcp-github` |
| scraper | `3002` | `droidmcp-scraper` |
| termux | `3003` | `droidmcp-termux` |
| network | `3004` | `droidmcp-network` |
| clipboard | `3005` | `droidmcp-clipboard` |
| media | `3006` | `droidmcp-media` |
| sqlite | `3007` | `droidmcp-sqlite` |
| sensors | `3008` | `droidmcp-sensors` |
| notifications | `3009` | `droidmcp-notifications` |
| contacts | `3010` | `droidmcp-contacts` |
| sms | `3011` | `droidmcp-sms` |
| llm-proxy | `3012` | `droidmcp-llmproxy` |
| automation | `3013` | `droidmcp-automation` |
| calendar | `3014` | `droidmcp-calendar` |

---

## Configuration reference

Everything is an environment variable prefixed with `DROIDMCP_`. Set it before
launching the binary.

### Shared by every server

| Variable | Default | Notes |
|----------|---------|-------|
| `DROIDMCP_TRANSPORT` | `http` | `http`: Streamable HTTP at `/mcp` and legacy SSE at `/sse` on one loopback listener. `stdio`: MCP over stdin/stdout to the process that launched the server — no listener, so port, TLS and key are unused. Any other value stops the server at startup. |
| `DROIDMCP_PORT` | per server, `3000`–`3014` ([table](#quick-start)) | TCP port for the HTTP listener (unused with stdio). Must be `1`–`65535` or the server refuses to start. |
| `DROIDMCP_<SERVER>_RATE_LIMITS` | per server (only SMS sending has one: `10/h`) | Comma-separated `tool=N/unit` caps on tool calls, unit `s`, `m`, `h` or `d`; `*` caps every call to the server; `off` removes a built-in limit. E.g. `DROIDMCP_SMS_RATE_LIMITS=send_sms=3/h,*=120/m`. A sliding window: never more than N calls in any period. Applies over every transport. An unknown tool name or bad syntax stops the server at startup. |
| `DROIDMCP_<SERVER>_DISABLED_TOOLS` | unset | Comma-separated tools to switch off, e.g. `DROIDMCP_TERMUX_DISABLED_TOOLS=run_command,termux_sms_send`. They are removed before the server starts: clients neither list nor call them. An unknown name stops the server at startup (and lists the valid ones), so a typo cannot leave a tool enabled. `<SERVER>` is the same name as in `DROIDMCP_<SERVER>_KEY`. |
| `DROIDMCP_API_KEY` | unset | Global key required in `X-DroidMCP-Key`. Unset means dev mode (except filesystem/termux/media/sqlite/github/sms/automation/calendar, which refuse to start over HTTP without one). Unused over stdio. |
| `DROIDMCP_<SERVER>_KEY` | unset | Per-server override, e.g. `DROIDMCP_GITHUB_KEY`. Wins over the global key. |
| `DROIDMCP_ALLOWED_HOSTS` | unset | Extra `Host` header values accepted besides loopback (comma-separated, no port). For reverse-proxy / port-forward front-ends. |
| `DROIDMCP_TLS_CERT` | unset | PEM certificate path. Both cert and key must be set to enable HTTPS + HSTS. |
| `DROIDMCP_TLS_KEY` | unset | PEM private key path. |
| `DROIDMCP_LOG_LEVEL` | `info` | `debug`, `info`, `warn`, or `error`. |
| `DROIDMCP_LOG_FORMAT` | `text` | `json` for structured logs; any other value is text. |

### Per-server

| Variable | Server | Default | Notes |
|----------|--------|---------|-------|
| `DROIDMCP_ROOT` | filesystem · media · sqlite | none (required) | Directory the server may act on. Must exist and be a directory. filesystem, media, and sqlite refuse to start if unset — the shared default of `/` would expose the whole device. |
| `DROIDMCP_FILESYSTEM_KEY` | filesystem | unset | Required (this or `DROIDMCP_API_KEY`); no dev mode. |
| `DROIDMCP_MAX_READ_BYTES` | filesystem | `10485760` (10 MiB) | Cap on bytes a single `read_file` buffers. Non-numeric or non-positive values are ignored. |
| `GITHUB_TOKEN` | github | none (required) | Personal Access Token. See the three accepted names below. |
| `GITHUB_APP_TOKEN` | github | — | Used if `GITHUB_TOKEN` is unset. |
| `GITHUB_FINE_GRAINED_TOKEN` | github | — | Used if the two above are unset. |
| `DROIDMCP_GITHUB_KEY` | github | unset | Required (this or `DROIDMCP_API_KEY`); no dev mode — the token grants full GitHub API access. |
| `DROIDMCP_SCRAPER_ALLOW_PRIVATE` | scraper | off | Set to `1` to allow loopback / RFC1918 / link-local / CGNAT targets. Off by default for SSRF safety. |
| `DROIDMCP_TERMUX_KEY` | termux | unset | Required (this or `DROIDMCP_API_KEY`); no dev mode. |
| `DROIDMCP_TERMUX_ALLOWLIST` | termux | none (required) | Comma-separated programs `run_command` may start: command names (`ls`) or absolute paths. A listed name also allows the absolute path that name resolves to in the server's `PATH`, but no other file with that name. The server refuses to start without it, or with a relative path entry; `*` (alone) explicitly allows any program and logs a warning. Not needed when `run_command` is in `DROIDMCP_TERMUX_DISABLED_TOOLS`. |
| `DROIDMCP_NETWORK_ALLOW_PUBLIC` | network | off | Set to `1` to allow non-private scan/`check_ports` targets. Off by default. |
| `DROIDMCP_NETWORK_DB` | network | `~/.droidmcp/network-devices.json` | Path to the persistent device inventory JSON. |
| `DROIDMCP_CLIPBOARD_HISTORY_ENTRIES` | clipboard | `32` | Max history entries. Clamped to `1`–`1024`. |
| `DROIDMCP_CLIPBOARD_HISTORY_BYTES` | clipboard | `65536` (64 KiB) | Max total history bytes. Clamped to `1024`–`16777216` (16 MiB). |
| `DROIDMCP_MEDIA_KEY` | media | unset | Required (this or `DROIDMCP_API_KEY`); no dev mode. |
| `DROIDMCP_MEDIA_FFMPEG` | media | PATH lookup | Explicit path to the `ffmpeg` binary used by `convert_image`, `thumbnail`, and `extract_audio`. |
| `DROIDMCP_MEDIA_EXIFTOOL` | media | PATH lookup | Explicit path to `exiftool`; when present, enriches `get_metadata`. |
| `DROIDMCP_SQLITE_KEY` | sqlite | unset | Required (this or `DROIDMCP_API_KEY`); no dev mode. |
| `DROIDMCP_SMS_KEY` | sms | unset | Required (this or `DROIDMCP_API_KEY`); no dev mode — it reads OTP/2FA messages and can send real SMS. |
| `DROIDMCP_OLLAMA_HOST` | llm-proxy | `http://127.0.0.1:11434` | Address of the Ollama daemon. Accepts `host`, `host:port` or a full URL. The IPv4 literal is deliberate: under Termux/proot `localhost` often resolves to `::1` only. |
| `DROIDMCP_LLMPROXY_ALLOW_REMOTE` | llm-proxy | off | Set to `1` to allow a daemon outside the device/LAN. Off by default so prompts do not leave the network; the server refuses to start on a public host without it. |
| `DROIDMCP_LLMPROXY_KEY` | llm-proxy | unset | Per-server key. Note the name has no separator: the server is `mcp-llm-proxy` but the variable is `LLMPROXY`, matching the `cmd/llmproxy` binary. A misspelling is not an error — the server starts in dev mode with auth disabled. |
| `DROIDMCP_AUTOMATION_KEY` | automation | unset | Required (this or `DROIDMCP_API_KEY`); no dev mode — tasks run commands unattended. |
| `DROIDMCP_AUTOMATION_ALLOWLIST` | automation | none (required) | Comma-separated command names or absolute paths that task scripts may start. The server refuses to start without it; there is no allow-all default. Builtins (`echo`, `printf`, `test`, …) need no entry. |
| `DROIDMCP_AUTOMATION_DB` | automation | `~/.droidmcp/automation-tasks.json` | Path to the task store. Each task's recent runs live beside it, one file per task in a `-history` directory (`automation-tasks-history/` by default). A corrupt task store stops the server at startup instead of being overwritten. |
| `DROIDMCP_AUTOMATION_TZ` | automation | `TZ`, then Android's zone | IANA time zone for cron expressions, e.g. `America/Bogota`. An unknown name stops the server at startup. |
| `DROIDMCP_CALENDAR_KEY` | calendar | unset | Required (this or `DROIDMCP_API_KEY`); no dev mode — the server holds the CalDAV account's password. |
| `DROIDMCP_CALDAV_URL` | calendar | none (required) | CalDAV address of the account: the server's DAV root, the calendar home, or one calendar's URL ([examples](#mcp-calendar)). Must be `https` unless the host is on the local network (loopback, private ranges, or CGNAT such as a Tailscale address), and must not carry credentials. |
| `DROIDMCP_CALDAV_USERNAME` | calendar | unset | Account name. Set together with the password, or neither for a server without authentication. |
| `DROIDMCP_CALDAV_PASSWORD` | calendar | unset | Password, preferably an app password the provider issues for this one client. |
| `DROIDMCP_CALENDAR_DEFAULT` | calendar | first writable calendar | Calendar (name or path) `create_event` uses when the call names none. |
| `DROIDMCP_CALENDAR_TZ` | calendar | `TZ`, then Android's zone | IANA time zone times are shown in, and local times without an offset are read in. An unknown name stops the server at startup. |

The GitHub token is resolved in order: `GITHUB_TOKEN`, then `GITHUB_APP_TOKEN`,
then `GITHUB_FINE_GRAINED_TOKEN`. The first one set is used and validated at
startup with a `GET /user` call; a bad token fails the server immediately
instead of failing every tool call later.

---

## Talking to a server

Let an MCP-aware client manage the session. Every server offers three
transports; use the first one your client supports:

| Transport | How to reach it | Notes |
|-----------|-----------------|-------|
| Streamable HTTP | `http://localhost:<port>/mcp` | The current MCP transport, supported by Claude Code and Gemini CLI. |
| SSE (legacy) | `http://localhost:<port>/sse` | For clients that only speak the older HTTP+SSE transport. Same listener, same key. |
| stdio | the client launches the binary with `DROIDMCP_TRANSPORT=stdio` | For a client running on the device itself (Claude Code or Gemini CLI inside Termux). No port, no key, nothing to keep running: the server lives as long as the client session. That last point matters for `mcp-automation` — its tasks only fire while the client is open, so run it over HTTP to keep schedules going. |

**Claude Code** — register the server with the CLI. `--scope user` makes it
available in every project (it is stored in `~/.claude.json`):

```bash
claude mcp add --transport http --scope user filesystem http://localhost:3000/mcp \
  --header "X-DroidMCP-Key: $DROIDMCP_API_KEY"
```

To share the entry with a project instead, commit a `.mcp.json` at its root.
Claude Code expands `${VAR}` in it, so the key itself stays out of the file:

```json
{
  "mcpServers": {
    "filesystem": {
      "type": "http",
      "url": "http://localhost:3000/mcp",
      "headers": { "X-DroidMCP-Key": "${DROIDMCP_API_KEY}" }
    }
  }
}
```

Over stdio, Claude Code starts the binary itself:

```bash
claude mcp add --env DROIDMCP_TRANSPORT=stdio --env DROIDMCP_ROOT="$HOME/workspace" \
  --transport stdio --scope user filesystem -- droidmcp-filesystem
```

Keep an option such as `--transport` between the last `--env` and the server
name; otherwise the CLI reads the name as one more `KEY=value` pair.

**Gemini CLI** — `~/.gemini/settings.json` (or `.gemini/settings.json` in a
project). Streamable HTTP goes in `httpUrl`; the legacy SSE endpoint would go in
`url`:

```json
{
  "mcpServers": {
    "filesystem": {
      "httpUrl": "http://localhost:3000/mcp",
      "headers": { "X-DroidMCP-Key": "<paste-the-key>" }
    }
  }
}
```

The same from the CLI:
`gemini mcp add --transport http --header "X-DroidMCP-Key: $DROIDMCP_API_KEY" filesystem http://localhost:3000/mcp`.

Over stdio:

```json
{
  "mcpServers": {
    "filesystem": {
      "command": "droidmcp-filesystem",
      "env": {
        "DROIDMCP_TRANSPORT": "stdio",
        "DROIDMCP_ROOT": "$HOME/workspace"
      }
    }
  }
}
```

Gemini CLI removes variables whose names contain `KEY`, `TOKEN`, `SECRET` and
similar from the environment it hands to stdio servers. List anything such a
server needs in `env` — for `mcp-github`, `"GITHUB_TOKEN": "$GITHUB_TOKEN"`
(values in `env` are expanded from your shell).

Switch the scheme to `https://` once TLS is configured.

**Inspecting by hand.** Streamable HTTP is plain request/response, so `curl` can
drive a session. Send `initialize`, keep the `Mcp-Session-Id` the reply sets,
and send it back with each call:

```bash
H=(-H "X-DroidMCP-Key: $DROIDMCP_API_KEY" -H 'Content-Type: application/json' -H 'Accept: application/json, text/event-stream')
curl -sD - "${H[@]}" http://localhost:3000/mcp \
  -d '{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"curl","version":"0"}}}'
curl -s "${H[@]}" -H "Mcp-Session-Id: <from-the-reply>" http://localhost:3000/mcp \
  -d '{"jsonrpc":"2.0","id":2,"method":"tools/list"}'
```

For anything interactive, the [MCP Inspector](https://github.com/modelcontextprotocol/inspector)
is easier. The health check needs no key at all:

```bash
curl -fsS http://localhost:3000/healthz
```

In the tool reference below, arguments are the JSON object a client sends as the
`arguments` of a `tools/call` request. "Required" means the call fails with an
error result if the argument is missing.

---

## Tool reference

Notation for every table: **Required** marks arguments that must be present;
**Default** is the value used when the argument is omitted. Unless stated
otherwise, string paths in `mcp-filesystem` are relative to `DROIDMCP_ROOT`.

### mcp-filesystem

Sandboxed file operations under `DROIDMCP_ROOT`. Paths are validated on every
call: absolute paths are rejected, `..` traversal is rejected, and symlinks are
resolved and re-checked so a link inside the root cannot point outside it. This
server requires both `DROIDMCP_ROOT` and a key, and has no dev mode. Error
messages name paths relative to the root (`rename a.txt b/c.txt: …`) and never
disclose where the root lives on the device; `mcp-media` and `mcp-sqlite` do the
same.

**`read_file`** — read a file, optionally a byte range.

| Argument | Type | Required | Default | Description |
|----------|------|:---:|---------|-------------|
| `path` | string | yes | — | File path relative to root. |
| `offset` | number | no | `0` | Byte offset to start reading at. Must be non-negative. |
| `length` | number | no | `0` | Max bytes to read; `0` reads to end. Must be non-negative and not exceed `DROIDMCP_MAX_READ_BYTES`. |

An unbounded read of a file larger than the cap returns an error telling you to
page it with `offset`/`length` rather than silently truncating.

**`read_file_lines`** — read a 1-indexed inclusive line range.

| Argument | Type | Required | Default | Description |
|----------|------|:---:|---------|-------------|
| `path` | string | yes | — | File path relative to root. |
| `start` | number | yes | — | First line (1-indexed). Must be `>= 1`. |
| `end` | number | no | `0` | Last line, inclusive. `0` means end of file; otherwise must be `>= start`. |

**`write_file`** — write or create a file. Parent directories are created
(`0755`); the file is written `0644`, overwriting any existing content.

| Argument | Type | Required | Description |
|----------|------|:---:|-------------|
| `path` | string | yes | File path relative to root. |
| `content` | string | yes | Content to write. |

**`list_directory`** — list a directory as a JSON array of entries. Each entry
is `{name, type, size, mode, mode_octal, modified, uid, gid}` where `type` is
`file`, `dir`, `symlink`, or `other`, `modified` is RFC3339 UTC, and `uid`/`gid`
are present only on Unix.

| Argument | Type | Required | Description |
|----------|------|:---:|-------------|
| `path` | string | yes | Directory path relative to root. |

**`stat`** — metadata for a single path, same shape as one `list_directory`
entry. Uses `Lstat`, so a symlink is reported as `symlink` rather than followed.

| Argument | Type | Required | Description |
|----------|------|:---:|-------------|
| `path` | string | yes | Path relative to root. |

**`search_files`** — recursive name search. Provide exactly one of `pattern` or
`regex`; the pattern/regex is matched against each entry's name. Returns paths
relative to the search root, one per line, or `No matches found`.

| Argument | Type | Required | Default | Description |
|----------|------|:---:|---------|-------------|
| `root` | string | no | `.` | Directory to start from (relative to root). |
| `pattern` | string | one of | — | Glob (`filepath.Match` syntax). Mutually exclusive with `regex`. |
| `regex` | string | one of | — | Regular expression. Mutually exclusive with `pattern`. |
| `max_results` | number | no | `0` | Stop after this many matches; `0` is unlimited. |

**`delete_file`** — delete a file or directory. A path that does not exist is an
error, with or without `recursive`, and the root itself (`.`) is never deleted.

| Argument | Type | Required | Default | Description |
|----------|------|:---:|---------|-------------|
| `path` | string | yes | — | Path relative to root. |
| `recursive` | boolean | no | `false` | Remove non-empty directories recursively. Without it, a non-empty directory errors with a hint. |

**`move_file`** — move or rename. Backed by `os.Rename`, so source and
destination must be on the same filesystem. Missing parent directories of the
destination are created, as `write_file` and `copy_file` do; moving the root
itself, or a directory into its own subtree, is refused.

| Argument | Type | Required | Description |
|----------|------|:---:|-------------|
| `source` | string | yes | Source path relative to root. |
| `destination` | string | yes | Destination path relative to root. |

**`copy_file`** — copy a file, or recursively copy a directory tree. File modes
are preserved (a copy made through a symlink keeps the target's mode); symlinks
encountered during a directory copy are skipped. A directory cannot be copied
into itself or onto one of its ancestors, including through a symlink alias, and
the source must be a regular file or a directory (a FIFO is refused).

| Argument | Type | Required | Description |
|----------|------|:---:|-------------|
| `source` | string | yes | Source path relative to root. |
| `destination` | string | yes | Destination path relative to root. |

### mcp-github

Full GitHub operations via a token, built on `google/go-github`. Because the
token can read private repos and push commits/PRs, this server **requires a key
and has no dev mode** (`DROIDMCP_GITHUB_KEY` or `DROIDMCP_API_KEY`). List calls
accept `per_page` (max 100, default 30) and `page` (default 1); responses embed
a `_rate_limit` block, and a rate-limit error surfaces the reset time so an
agent can back off. `owner` and `repo` are required on every repo-scoped tool.

**Repositories**

| Tool | Required args | Optional args |
|------|---------------|---------------|
| `list_repos` | — | `per_page`, `page` |
| `get_repo` | `owner`, `repo` | — |
| `list_branches` | `owner`, `repo` | `protected_only` (bool), `per_page`, `page` |
| `list_tags` | `owner`, `repo` | `per_page`, `page` |
| `list_releases` | `owner`, `repo` | `per_page`, `page` |
| `list_commits` | `owner`, `repo` | `sha` (SHA/branch to start from), `path` (only commits touching it), `author`, `per_page`, `page` |
| `get_commit` | `owner`, `repo`, `sha` (SHA, branch, or tag) | — |
| `fork_repo` | `owner`, `repo` | `organization` (fork into), `name` (rename fork), `default_branch_only` (bool) |

**Issues**

| Tool | Required args | Optional args |
|------|---------------|---------------|
| `create_issue` | `owner`, `repo`, `title` | `body`, `labels` (array) |
| `list_issues` | `owner`, `repo` | `state` (`open` default, `closed`, `all`), `per_page`, `page` |
| `comment_issue` | `owner`, `repo`, `number`, `body` | — |
| `close_issue` | `owner`, `repo`, `number` | `state_reason` (`completed` default, `not_planned`) |
| `label_issue` | `owner`, `repo`, `number`, `labels` (array) | `replace` (bool: replace vs append) |

`comment_issue` works on both issues and pull requests (a PR is an issue on the
GitHub API).

**Pull requests**

| Tool | Required args | Optional args |
|------|---------------|---------------|
| `get_pr` | `owner`, `repo`, `number` | — |
| `create_pr` | `owner`, `repo`, `title`, `head`, `base` | `body`, `draft` (bool) |
| `review_pr` | `owner`, `repo`, `number`, `event` (`APPROVE`, `REQUEST_CHANGES`, `COMMENT`) | `body` (required when `event` is `REQUEST_CHANGES`) |
| `merge_pr` | `owner`, `repo`, `number` | `commit_title`, `commit_message`, `merge_method` (`merge` default, `squash`, `rebase`), `sha` (merge only if head matches) |

**Files**

| Tool | Required args | Optional args |
|------|---------------|---------------|
| `get_file` | `owner`, `repo`, `path` | `ref` (commit/branch/tag; default the repo's default branch). Base64 is auto-decoded. |
| `commit_file` | `owner`, `repo`, `path`, `content`, `message` | `branch` (default the repo's default branch). Creates or updates the file via the Content API. |

**Search**

| Tool | Required args | Optional args |
|------|---------------|---------------|
| `search_code` | `query` | `sort` (`indexed`), `order` (`asc`/`desc`, default `desc`), `per_page`, `page`. Query uses GitHub search syntax, e.g. `language:go addr in:file repo:owner/name`. |
| `search_issues` | `query` | `sort` (`comments`/`created`/`updated`), `order`, `per_page`, `page`. Searches issues and PRs. |

### mcp-scraper

Chromium-free scraping on `net/http` + `goquery`. **SSRF protection is on by
default**: targets resolving to loopback, RFC1918, IPv6 ULA, link-local,
multicast, or CGNAT ranges are refused unless `DROIDMCP_SCRAPER_ALLOW_PRIVATE=1`.
Requests always go straight to the target: `HTTP_PROXY`/`HTTPS_PROXY` are
ignored, because through a proxy the address check would see the proxy rather
than the target. Responses are cached in an in-memory LRU with a 5-minute TTL
(concurrent calls for the same page share one request); response bodies are
capped at 10 MiB.

**Common arguments** — accepted by every scraper tool:

| Argument | Type | Default | Description |
|----------|------|---------|-------------|
| `headers` | object | — | Map of request header name to value. |
| `user_agent` | string | — | Override the `User-Agent` for this request. |
| `timeout_seconds` | number | `20` | Per-request timeout. Max `60`. |
| `no_cache` | boolean | `false` | Bypass the response cache for this call. |
| `wait_selector` | string | — | Retry the fetch until this CSS selector matches (helps with server-rendered/lazy pages). |
| `wait_attempts` | number | `3` | Max retries when `wait_selector` is set. Max `10`. |
| `wait_interval_ms` | number | `1000` | Delay between retries when `wait_selector` is set. |

**Tool-specific arguments:**

| Tool | Required args | Extra optional args | Returns |
|------|---------------|---------------------|---------|
| `fetch_page` | `url` (http/https only) | — | JSON `{url, status, headers, body, ...}`. |
| `extract_text` | `url` | `selector` (default `<body>`) | Clean visible text, with a space between blocks and table cells. |
| `extract_links` | `url` | `selector` (default `a[href]`) | Absolute URLs with anchor text and `rel`. |
| `extract_table` | `url` | `selector` (default `table`) | Tables as structured JSON: one object per row, keyed by the header cells. A row's own `<th>` counts as a cell, a column without a header is `colN` (from 0), and a repeated one gets `_2`, `_3`, …. |
| `extract_metadata` | `url` | — | Title, description, canonical, `og:*`, `twitter:*`. |
| `search_in_page` | `url`, `query` | `regex` (bool), `case_sensitive` (bool), `selector` (default `<body>`), `max_results` (default `20`, max `100`), `context_chars` (default `80`, max `500`) | Matches with surrounding context. |

Pages in another encoding (`Content-Type`, `<meta charset>` or a byte order
mark) are converted to UTF-8.

For `search_in_page`, `query` is literal text unless `regex` is `true`, in which
case it is a Go regular expression; matching is case-insensitive unless
`case_sensitive` is `true`.

### mcp-termux

Direct access to the Termux environment. This server hands the caller real
authority over the device, so it **requires a key and has no dev mode**. The
`termux_*` wrapper tools additionally need the `termux-api` package and the
Termux:API app (see [`setup-termux.md`](setup-termux.md)).

**`run_command`** — execute a program. It runs the binary directly with no shell,
so there is no glob/pipe/redirect expansion: pass arguments through `args`, not
as a single string. Returns JSON `{stdout, stderr, exit_code, ...}`; each output
stream is capped at 1 MiB.

| Argument | Type | Required | Default | Description |
|----------|------|:---:|---------|-------------|
| `command` | string | yes | — | The program to execute (no shell). |
| `args` | string[] | no | `[]` | Arguments passed to the program. |
| `cwd` | string | no | — | Working directory for the child process. |
| `env_extra` | object | no | — | Extra environment variables on top of the parent env. `PATH` and the variables that can make a program run other code (`LD_*`, `DYLD_*`, `BASH_ENV`, `ENV`, `BASH_FUNC_*`, `SHELLOPTS`, `BASHOPTS`) are rejected — they could bypass the allowlist. |
| `timeout_seconds` | number | no | `30` | Per-call timeout. Max `300`. |

The program gets the server's environment without the variables whose names look
like credentials (see `read_env`), such as `DROIDMCP_TERMUX_KEY` or
`GITHUB_TOKEN`. One that needs such a value takes it from a file of its own, or
from `env_extra`.

`command` must be allowed by `DROIDMCP_TERMUX_ALLOWLIST` or the call is refused:
a command name must be listed as such, and an absolute path must be listed
itself or be the file a listed name resolves to in the server's `PATH` (so with
`ls` listed, `/data/data/com.termux/files/usr/bin/ls` works, but a copy named
`ls` elsewhere does not). Relative paths such as `./ls` are refused.
The variable is mandatory: the server will not start without it, and allowing
everything takes an explicit `*`. Note that the allowlist is a coarse control:
an allowlisted interpreter (`sh`, `python`, …) can still run other code, so
treat it as reducing blast radius rather than a strict sandbox. If you only want
the Termux:API wrappers below, switch `run_command` off with
`DROIDMCP_TERMUX_DISABLED_TOOLS=run_command` and no allowlist is needed.

**`install_pkg`** — install a package via `pkg install -y`.

| Argument | Type | Required | Default | Description |
|----------|------|:---:|---------|-------------|
| `package` | string | yes | — | Name of one package in the configured repositories, e.g. `openssh`. Paths, `.deb` files, versions (`name=1.0`) and a trailing `-` (which asks apt to remove the package) are rejected. |
| `timeout_seconds` | number | no | `30` | Per-call timeout. Max `300`. |

**`list_pkgs`** — list installed packages. No arguments.

**`read_env`** — read environment variables. Returns `{name, value}` for a named
variable, or `{vars: {...}}` when `name` is omitted. Values of variables whose
names look like credentials — containing `TOKEN`, `SECRET`, `PASSWORD`,
`API_KEY`, or `KEY` as a word, such as `GITHUB_TOKEN` or `DROIDMCP_TERMUX_KEY` —
come back as `[REDACTED]`, and their names are listed in `redacted`, so a
prompt-injected model cannot read the server's own secrets.

| Argument | Type | Required | Description |
|----------|------|:---:|-------------|
| `name` | string | no | Variable to read; omit to list all. |

**`get_storage`** — storage usage (total/used/available bytes). With no `path`,
reports Termux home, prefix, and shared storage.

| Argument | Type | Required | Description |
|----------|------|:---:|-------------|
| `path` | string | no | Inspect this path instead of the default set. |

**Termux:API wrappers** (need `termux-api`). They are fixed commands rather than
caller-chosen ones, so they run without being in the allowlist; switch off any
you do not want with `DROIDMCP_TERMUX_DISABLED_TOOLS` (`install_pkg` and
`list_pkgs` too):

| Tool | Required args | Optional args |
|------|---------------|---------------|
| `termux_battery_status` | — | `timeout_seconds` |
| `termux_location` | — | `provider` (`gps` default, `network`, `passive`), `request` (`once` default, `last`; `updates` is rejected: it streams forever), `timeout_seconds` |
| `termux_notification` | — | `title`, `content`, `id` (reuse to replace a prior notification) |
| `termux_toast` | `text` | — |
| `termux_sms_send` | `number` (digits with an optional `+`, comma-separated, at most 10), `text` | — (needs SMS permission granted to Termux:API). Sends a real message; validated like `mcp-sms`'s `send_sms` (body at most 4000 characters), with the body on stdin, and limited to 10 per hour by default (`DROIDMCP_TERMUX_RATE_LIMITS`). |
| `termux_tts_speak` | `text` | `language` (BCP47, e.g. `en-US`), `rate` (`1.0` = normal), `pitch` (`1.0` = normal) |

### mcp-network

LAN discovery via concurrent TCP probes. **Targets must be in a private range by
default**; set `DROIDMCP_NETWORK_ALLOW_PUBLIC=1` to permit public hosts. Scan
results are persisted to the inventory at `DROIDMCP_NETWORK_DB` (default
`~/.droidmcp/network-devices.json`) and are what `list_devices` /
`get_device_info` read back.

**`scan_network`** — scan a subnet for active hosts. Returns JSON per host with
IP, MAC (from ARP), and open ports, and records them in the inventory.

| Argument | Type | Required | Default | Description |
|----------|------|:---:|---------|-------------|
| `subnet` | string | no | auto-detected | CIDR to scan, e.g. `192.168.1.0/24`. Empty auto-detects the local subnet from the kernel's interface mask. Android 11+ hides interfaces from apps, so there it scans the `/24` around the Wi-Fi address (needs Termux:API) and says so in `note`. |
| `timeout_seconds` | number | no | `30` | Per-call timeout. Max `120`. |

**`check_ports`** — concurrent TCP port check on one host. Returns
`{host, resolved, ports: [{port, open, unchecked}], note}`. A port the timeout
ran out on before it could be probed is `"unchecked": true`: its state is
unknown, not closed, and `note` says so.

| Argument | Type | Required | Default | Description |
|----------|------|:---:|---------|-------------|
| `host` | string | yes | — | IP or hostname. |
| `ports` | string | no | common set | Comma-separated ports. The default set is `21,22,23,25,53,80,110,135,139,143,443,445,993,995,1723,3306,3389,5900,8080`. |
| `timeout_seconds` | number | no | `15` | Per-call timeout. Max `60`. |

**`nslookup`** — forward DNS. Returns `{host, addrs}`.

| Argument | Type | Required | Description |
|----------|------|:---:|-------------|
| `host` | string | yes | Hostname to resolve. |

**`reverse_dns`** — reverse DNS. Returns `{ip, names}`.

| Argument | Type | Required | Description |
|----------|------|:---:|-------------|
| `ip` | string | yes | IP address to look up. |

**`traceroute`** — trace the path to a host. Shells out to `traceroute` or
`tracepath`; the latter needs no root.

| Argument | Type | Required | Default | Description |
|----------|------|:---:|---------|-------------|
| `host` | string | yes | — | Target host. |
| `max_hops` | number | no | `30` | Max TTL hops to probe. |
| `timeout_seconds` | number | no | `30` | Per-call timeout. Max `120`. |

**`network_info`** — local metadata: default gateway (from `/proc/net/route`),
DNS servers, interfaces, and detected subnet. No arguments. On Android 11+ apps
can read neither the interfaces nor `/proc/net/route`, so expect the DNS servers
and the assumed Wi-Fi `/24`, flagged in `note`.

**`list_devices`** — every device remembered from prior `scan_network` runs. No
arguments. Empty until you run a scan.

**`get_device_info`** — remembered details (MAC, open ports, first/last seen)
for one device.

| Argument | Type | Required | Description |
|----------|------|:---:|-------------|
| `device` | string | yes | IP or MAC address seen in a previous scan. |

### mcp-clipboard

Clipboard bridge between Android and the agent. Requires the `termux-api`
package and the Termux:API app; without them the tools fail with a hint naming
the missing step. Writes are also recorded in a bounded in-process history
(default 32 entries / 64 KiB, configurable via the two `..._HISTORY_...`
variables).

**`get_clipboard`** — read the clipboard. Returns
`{text, bytes_len, base64, is_utf8, truncated, note}`; binary content is
recoverable from `base64`. No arguments. On Android 10 and later only the app in
the foreground (or the keyboard) may read the clipboard: a read while Termux is
in the background comes back empty, with no error. An empty result therefore
carries a `note` saying it does not prove the clipboard is empty; bring Termux
to the foreground and read again to be sure.

**`set_clipboard`** — write the clipboard, replacing its content. Provide
exactly one of `text` or `text_base64`; providing both or neither is an error.
Because of the restriction above, the previous content usually cannot be read
first from the background, so it cannot be restored afterwards.

| Argument | Type | Required | Description |
|----------|------|:---:|-------------|
| `text` | string | one of | UTF-8 text to write. |
| `text_base64` | string | one of | Base64-encoded bytes, for non-UTF-8/binary content. |

**`clear_clipboard`** — clear the system clipboard and the in-process history.
Returns `{ok, history_cleared}`. No arguments.

**`clipboard_history`** — the in-process history of writes, oldest first. No
arguments.

### mcp-media

Browsing and transformation of on-device media under `DROIDMCP_ROOT`. Paths are
validated exactly as in `mcp-filesystem` — absolute paths and `..` are rejected,
and symlinks are resolved and re-checked so a link inside the root cannot point
outside it. Like filesystem, this server **requires both `DROIDMCP_ROOT` and a
key and has no dev mode**: it reads and writes files and spawns subprocesses.
`list_media` and image dimensions are pure Go; the transform tools shell out to
`ffmpeg` (`pkg install ffmpeg`), and `get_metadata` is enriched by `exiftool`
when it is installed. Every `path`/`source`/`destination` is relative to
`DROIDMCP_ROOT`.

**`list_media`** — list media files under a directory. Returns a JSON array of
`{name, path, type, ext, size, modified}` where `type` is `image`, `video`, or
`audio`, `path` is relative to root, and `modified` is RFC3339 UTC. Non-media
files are skipped.

| Argument | Type | Required | Default | Description |
|----------|------|:---:|---------|-------------|
| `path` | string | no | `.` | Directory to scan, relative to root. |
| `types` | string[] | no | all kinds | Filter by kind: any of `image`, `video`, `audio`. |
| `recursive` | boolean | no | `false` | Descend into subdirectories. |
| `max_results` | number | no | `0` | Stop after this many matches; `0` is unlimited. |

**`get_metadata`** — metadata for one media file. Always returns
`{path, type, ext, size, modified}`; adds `width`/`height` for images the stdlib
can decode a header for (JPEG, PNG, GIF), and an `exif` object with the full tag
set when `exiftool` is installed (absolute-path fields are stripped).

| Argument | Type | Required | Description |
|----------|------|:---:|-------------|
| `path` | string | yes | Media file relative to root. |

**`convert_image`** — convert an image and/or resize it via `ffmpeg`. The output
format is taken from the destination extension. Returns JSON
`{ok, tool, source, destination, exit_code, duration_ms}`; a non-zero exit
surfaces the tail of ffmpeg's stderr. The output is written next to the
destination under a temporary name and takes its place only when the run ends
well, so a failed run, or one that produces nothing, leaves an existing
destination as it was; `error` then says why when ffmpeg does not. Sources that
make ffmpeg open other files, such as playlists (`.m3u8`) and `concat` scripts,
are refused: what they name could be outside the root.

| Argument | Type | Required | Default | Description |
|----------|------|:---:|---------|-------------|
| `source` | string | yes | — | Source image relative to root. |
| `destination` | string | yes | — | Destination relative to root; the extension picks the format. Must differ from `source`. |
| `width` | number | no | `0` | Target width in px. `0` keeps aspect from `height` (or the original when both are `0`). |
| `height` | number | no | `0` | Target height in px. `0` keeps aspect from `width`. |
| `quality` | number | no | — | Quality `1`–`100` (higher is better). Applied to JPEG destinations only. |
| `timeout_seconds` | number | no | `120` | Per-call timeout. Max `600`. |

**`thumbnail`** — a single scaled frame from an image or video via `ffmpeg`. For
video, the frame is grabbed at `timestamp`. Same result shape as `convert_image`.

| Argument | Type | Required | Default | Description |
|----------|------|:---:|---------|-------------|
| `source` | string | yes | — | Source media relative to root. |
| `destination` | string | yes | — | Destination image relative to root. Must differ from `source`. |
| `width` | number | no | `320` | Thumbnail width in px (height auto when omitted). |
| `height` | number | no | `0` | Thumbnail height in px; `0` keeps aspect ratio. |
| `timestamp` | string | no | `0` | For video: seek position, seconds (`5`) or `HH:MM:SS` (`00:00:05`). |
| `timeout_seconds` | number | no | `120` | Per-call timeout. Max `600`. |

**`extract_audio`** — extract the audio track from a video via `ffmpeg -vn`. By
default the stream is copied without re-encoding. Same result shape as
`convert_image`.

| Argument | Type | Required | Default | Description |
|----------|------|:---:|---------|-------------|
| `source` | string | yes | — | Source video relative to root. |
| `destination` | string | yes | — | Destination audio relative to root. Must differ from `source`. |
| `codec` | string | no | `copy` | Audio codec, e.g. `mp3`, `aac`, `flac`. `copy` re-muxes without re-encoding. |
| `bitrate` | string | no | — | Target bitrate when re-encoding, e.g. `192k`. Ignored when `codec` is `copy`. |
| `timeout_seconds` | number | no | `120` | Per-call timeout. Max `600`. |

The transform tools fail with an install hint when `ffmpeg` is not found. Set
`DROIDMCP_MEDIA_FFMPEG` / `DROIDMCP_MEDIA_EXIFTOOL` to pin a specific binary.

---

### mcp-sqlite

Local SQLite databases stored as files under `DROIDMCP_ROOT`. The engine is
`modernc.org/sqlite`, a pure-Go implementation, so the binary needs no CGO and no
`libsqlite3`. Paths are validated exactly as in `mcp-filesystem` — absolute paths
and `..` are rejected, and symlinks are resolved and re-checked. Like filesystem,
this server **requires both `DROIDMCP_ROOT` and a key and has no dev mode**: it
creates files and executes arbitrary SQL.

Every `db` and `destination` is relative to `DROIDMCP_ROOT`. All user values must
be passed through the `args` array rather than being formatted into the SQL text:
they are bound as parameters, which is what keeps statements injection-safe. Use
`?` placeholders in `sql`, one per element of `args`, in order. Numbers, strings,
booleans, and `null` are accepted; an integral number binds as an integer.

Only `open_db` creates a database — `query`, `execute`, `list_tables`,
`describe_table`, and `export_csv` return an error for a path that does not exist
yet, so a typo can never silently create an empty database. Connections are pooled
and reused across calls within a running server, with a single writer so
concurrent calls do not race on the file.

**`open_db`** — open a database, creating the file (and any missing parent
directories) if it does not exist. Returns `{path, created, sqlite_version}`,
where `created` is `true` only when this call made the file. Calling it first is
optional; the other tools open an existing database lazily.

| Argument | Type | Required | Description |
|----------|------|:---:|-------------|
| `db` | string | yes | Database file path relative to root, e.g. `data/app.db`. |

**`query`** — run a read-only statement and return its rows. It executes on a
connection opened read-only (`mode=ro`), so the SQLite engine rejects any write
— including one stacked after a `SELECT` (`SELECT 1; DELETE …`) or fronted by a
CTE (`WITH … DELETE …`); the leading-keyword check (`SELECT`, `WITH`, `PRAGMA`,
`EXPLAIN`, `VALUES`) is just a friendlier early error pointing you at `execute`.
`query`, `execute` and `export_csv` all reject `ATTACH DATABASE` and
`VACUUM … INTO`, which take a file path from the SQL text and would bypass the
root confinement (plain `VACUUM` is allowed).
Returns `{columns, rows, count, truncated}`, where `rows` is a JSON array of
column-keyed objects and `truncated` is `true` when more rows existed than
`max_rows` allowed. TEXT/BLOB values are returned as strings, and dates exactly
as they are stored. Columns that share a name (`SELECT * FROM a JOIN b …`) come
back as `id`, `id_2`, ….

| Argument | Type | Required | Default | Description |
|----------|------|:---:|---------|-------------|
| `db` | string | yes | — | Database file path relative to root. Must already exist. |
| `sql` | string | yes | — | The statement; use `?` placeholders for values. |
| `args` | any[] | no | none | Positional parameters bound to the `?` placeholders, in order. |
| `max_rows` | number | no | `1000` | Cap on returned rows; `0` means unlimited. |
| `timeout_seconds` | number | no | `30` | Per-call timeout. Max `600`. |

**`execute`** — run a write statement (`INSERT`/`UPDATE`/`DELETE`, DDL such as
`CREATE`/`DROP`/`ALTER`, etc.). Returns `{rows_affected, last_insert_id}` where
the driver reports them. When a script fails between `BEGIN` and `COMMIT`, its
open transaction is rolled back and the error says so.

| Argument | Type | Required | Default | Description |
|----------|------|:---:|---------|-------------|
| `db` | string | yes | — | Database file path relative to root. Must already exist. |
| `sql` | string | yes | — | The statement; use `?` placeholders for values. |
| `args` | any[] | no | none | Positional parameters bound to the `?` placeholders, in order. |
| `timeout_seconds` | number | no | `30` | Per-call timeout. Max `600`. |

**`list_tables`** — list the user tables and views in a database. Internal
`sqlite_*` objects are excluded. Returns a JSON array of `{name, type}` where
`type` is `table` or `view`, ordered by name.

| Argument | Type | Required | Description |
|----------|------|:---:|-------------|
| `db` | string | yes | Database file path relative to root. Must already exist. |

**`describe_table`** — describe a table's columns via `PRAGMA table_info`. The
table name is validated against the schema before use, so it cannot be an
injection vector. Returns `{table, columns}` where each column is
`{cid, name, type, notnull, default, pk}`.

| Argument | Type | Required | Description |
|----------|------|:---:|-------------|
| `db` | string | yes | Database file path relative to root. Must already exist. |
| `table` | string | yes | Name of the table or view to describe. |

**`export_csv`** — run a read statement and stream its results into a CSV file
under root (a header row plus one row per record). Like `query` it runs on a
read-only (`mode=ro`) connection, so a write cannot slip in through the `sql`
argument. Returns `{path, rows, columns}`. The destination's parent directories
are created. The CSV is written to a temporary file in the same directory,
synced, and published with a rename only when the export completes, so a failure
mid-stream never touches pre-existing data. New files are private (`0600`); an
existing destination keeps its permissions, a read-only one is refused, and a
symlink destination is written through instead of being replaced. The directory
must be writable, and the destination must differ from the source database.

| Argument | Type | Required | Default | Description |
|----------|------|:---:|---------|-------------|
| `db` | string | yes | — | Database file path relative to root. Must already exist. |
| `sql` | string | yes | — | The `SELECT` whose rows are exported; use `?` placeholders for values. |
| `destination` | string | yes | — | Destination CSV path relative to root. Must differ from `db`. |
| `args` | any[] | no | none | Positional parameters bound to the `?` placeholders, in order. |
| `timeout_seconds` | number | no | `30` | Per-call timeout. Max `600`. |

---

### mcp-sensors

Read-only access to device sensors and status through Termux:API. Every tool
needs the `termux-api` package (`pkg install termux-api`) plus the Termux:API
Android app; a missing piece surfaces as an install hint. Nothing on the device
is modified, so — like `mcp-clipboard` — the server allows key-less dev mode on
localhost (set `DROIDMCP_SENSORS_KEY` or `DROIDMCP_API_KEY` to require auth).
Location data is privacy-sensitive: prefer running this server with a key.

Successful calls pass the Termux:API JSON through verbatim; failed calls return
the full run record (`stdout`, `stderr`, `exit_code`, `timed_out`). Termux:API
also reports some failures as JSON with exit status 0 — `{"error": …}` for a
missing permission, `{"API_ERROR": …}` when `termux-location` gets no fix. Those
are returned as errors, naming the permission and where to grant it, in every
server that uses Termux:API (sensors, notifications, contacts, SMS and the
`termux_*` tools of `mcp-termux`). Every tool
accepts `timeout_seconds` (default 15s — 30s for `get_location` — max 120s).

**`get_battery`** — battery status via `termux-battery-status`. Returns the
API's JSON: `health`, `percentage`, `plugged`, `status`, `temperature`,
`current`.

**`get_location`** — device location via `termux-location`. Returns the API's
JSON: `latitude`, `longitude`, `altitude`, `accuracy`, `bearing`, `speed`,
`provider`. A fresh GPS fix can take tens of seconds indoors; `request: "last"`
returns the cached fix immediately.

| Argument | Type | Required | Default | Description |
|----------|------|:---:|---------|-------------|
| `provider` | string | no | `network` | `gps`, `network`, or `passive`. |
| `request` | string | no | `once` | `once` (fresh fix) or `last` (cached, immediate). `updates` is rejected: it streams forever. |
| `timeout_seconds` | number | no | `30` | Per-call timeout. Max `120`. |

**`get_wifi_info`** — current WiFi connection via `termux-wifi-connectioninfo`.
Returns the API's JSON: SSID, BSSID, IP, link speed, RSSI, frequency.

**`get_brightness`** — screen brightness. Termux:API has no brightness getter
(`termux-brightness` only sets), so this reads the Android settings provider and
returns `{brightness (0-255), auto, source}`. On devices that restrict the
settings provider the tool errors with an explanation instead of guessing.

**`get_volume`** — volume of every audio stream via `termux-volume`. Returns
the API's JSON array: `[{stream, volume, max_volume}, …]`.

**`list_sensors`** — availability report plus hardware inventory. Returns
`{tools: {<tool>: {backend, available}}, hardware}` where `hardware` is the
`termux-sensor -l` sensor list when that wrapper is present (a `hardware_error`
string explains its absence otherwise; the availability map is still returned).

---

### mcp-notifications

Android notifications and Do Not Disturb status through Termux:API. Every tool
needs the `termux-api` package (`pkg install termux-api`) plus the Termux:API
Android app; a missing piece surfaces as an install hint. `send_notification`
and `dismiss_notification` have visible side effects but touch no files and run
no arbitrary code, so — like `mcp-clipboard` — the server allows key-less dev
mode on localhost (set `DROIDMCP_NOTIFICATIONS_KEY` or `DROIDMCP_API_KEY` to
require auth). Because posting notifications is user-visible, prefer running this
server with a key outside local development. Every tool accepts `timeout_seconds`
(default 15s, max 120s).

**`send_notification`** — post a notification via `termux-notification`. Returns
`{sent, id}`; `termux-notification` prints nothing on success, so a
system-assigned id is not echoed — pass your own `id` to update or later dismiss
the notification.

| Argument | Type | Required | Default | Description |
|----------|------|:---:|---------|-------------|
| `content` | string | yes | — | Notification body text. |
| `title` | string | no | — | Notification title. |
| `id` | string | no | — | Stable id; reuse to update, then pass to `dismiss_notification`. |
| `priority` | string | no | `default` | One of `min`, `low`, `default`, `high`, `max`. |
| `timeout_seconds` | number | no | `15` | Per-call timeout. Max `120`. |

**`list_notifications`** — active notifications via `termux-notification-list`.
Returns the API's JSON array (`id`, `tag`, `key`, `group`, `packageName`,
`title`, `content`, `when`). Requires the **Notification Access** permission to
be granted to Termux:API in Android settings. Without it the list is empty or,
on some devices, `termux-notification-list` never answers; the call then times
out with an error that says which access to grant. On Android 13 and later,
Android may refuse that access to a Termux:API installed from an APK file until
you allow restricted settings for it (see
[Troubleshooting](#troubleshooting)).

**`dismiss_notification`** — remove a notification via
`termux-notification-remove`. Takes a required `id` (one previously passed to
`send_notification`) and returns `{dismissed, id}`.

**`get_dnd_status`** — Do Not Disturb state. Termux:API has no DND getter, so
this reads `global zen_mode` from the Android settings provider and returns
`{dnd_enabled, mode, zen_mode, source}`, where `mode` is `off`,
`priority_only`, `total_silence`, or `alarms_only`. On devices that restrict the
settings provider the tool errors with an explanation instead of guessing.

---

### mcp-contacts

Read-only access to the Android address book through Termux:API
(`termux-contact-list`). Every tool needs the `termux-api` package
(`pkg install termux-api`) plus the Termux:API Android app, and Contacts
permission granted to it; a missing piece surfaces as an install hint. The
backend command takes **no arguments** — every filter (`query`, `name`,
`number`) is applied in memory, so nothing a caller types ever reaches a command
line. All tools are read-only, so — like `mcp-sensors` — the server allows
key-less dev mode on localhost (set `DROIDMCP_CONTACTS_KEY` or
`DROIDMCP_API_KEY` to require auth). Because the address book is personal data,
prefer running this server with a key outside local development. The tools that
call the backend accept `timeout_seconds` (default 15s, max 120s).

Termux:API's `ContactList` reports a `name` and a single phone `number` per
entry; those are the fields every tool returns.

**`search_contacts`** — filter the address book. `query` matches as a
case-insensitive substring of the contact name, or against the phone number with
spaces, dashes, dots and parentheses ignored on both sides. Returns
`{count, contacts:[{name, number}, …]}`.

| Argument | Type | Required | Default | Description |
|----------|------|:---:|---------|-------------|
| `query` | string | yes | — | Text matched against name or number. |
| `limit` | number | no | `50` | Max contacts returned. Clamped to `1`–`500`. |
| `timeout_seconds` | number | no | `15` | Per-call timeout. Max `120`. |

**`get_contact`** — fetch full records for a specific contact. Provide `name`
(exact, case-insensitive) and/or `number` (formatting ignored); at least one is
required and, when both are given, both must match. Returns
`{found, count, contacts:[…]}` — an array, since several entries can share a
name. `found` is `false` with an empty array when nothing matches (not an
error).

| Argument | Type | Required | Default | Description |
|----------|------|:---:|---------|-------------|
| `name` | string | one of name/number | — | Exact contact name (case-insensitive). |
| `number` | string | one of name/number | — | Exact phone number (formatting ignored). |
| `timeout_seconds` | number | no | `15` | Per-call timeout. Max `120`. |

**`list_groups`** — documented stub. Termux:API exposes no contact-groups
endpoint, so this returns `{supported:false, groups:[], note}` rather than
fabricated data. Use `search_contacts` or `export_contacts` instead.

**`export_contacts`** — export the address book, optionally filtered by `query`
(same matching as `search_contacts`), as JSON or vCard 3.0. `format` is `json`
(default) — returns `{format, count, contacts:[…]}` — or `vcard`, which returns
`{format, count, vcard}` where `vcard` is ready-to-save `.vcf` text (each record
`BEGIN:VCARD`/`VERSION:3.0`/`FN`/`TEL`/`END:VCARD`, with values escaped per
RFC 6350). Contacts without a number omit the `TEL` line.

| Argument | Type | Required | Default | Description |
|----------|------|:---:|---------|-------------|
| `format` | string | no | `json` | `json` or `vcard`. |
| `query` | string | no | — | Optional filter; matches name or number. |
| `timeout_seconds` | number | no | `15` | Per-call timeout. Max `120`. |

---

### mcp-sms

Android SMS through Termux:API (`termux-sms-list`, `termux-sms-send`). Every tool
needs the `termux-api` package (`pkg install termux-api`) plus the Termux:API
Android app, with the SMS permissions granted to it; a missing piece surfaces as
an install hint. This is the **highest-privilege** Termux:API server, so it has
**no dev mode** — it refuses to start without `DROIDMCP_SMS_KEY` or
`DROIDMCP_API_KEY`, because reading messages exposes one-time passcodes and 2FA
codes, and `send_sms` dispatches a real, billable, irreversible message. Every
tool accepts `timeout_seconds` (default 15s, max 120s).

**`list_sms`** — stored messages via `termux-sms-list`. Returns the API's JSON
array (fields such as `threadid`, `type`, `read`, `number`, `received`, `body`).
Treat the output as sensitive — it can contain OTP/2FA codes.

| Argument | Type | Required | Default | Description |
|----------|------|:---:|---------|-------------|
| `type` | string | no | `all` | Message box: `all`, `inbox`, `sent`, `draft`, `outbox`, `failed`, `queued`. |
| `limit` | number | no | `10` | Max messages returned. Clamped to `1`–`500`. |
| `offset` | number | no | `0` | Messages to skip (paging). |
| `timeout_seconds` | number | no | `15` | Per-call timeout. Max `120`. |

**`search_sms`** — fetch a page via `termux-sms-list` and filter it in memory.
`query` matches the message body (case-insensitive substring); `number` matches
the address with spaces, dashes and parentheses ignored on both sides, or as
text for a sender with a name instead of a number (`BBVA`). At least
one of `query`/`number` is required; when both are given, both must match.
Returns `{count, messages:[…]}`. The filters never touch a command line.

| Argument | Type | Required | Default | Description |
|----------|------|:---:|---------|-------------|
| `query` | string | one of query/number | — | Text matched in the body (case-insensitive). |
| `number` | string | one of query/number | — | Address matched (formatting ignored), or a sender's name. |
| `type` | string | no | `all` | Message box to scan (same values as `list_sms`). |
| `limit` | number | no | `100` | Max messages scanned/returned. Clamped to `1`–`500`. |
| `timeout_seconds` | number | no | `15` | Per-call timeout. Max `120`. |

**`send_sms`** — send a real SMS via `termux-sms-send`. **This dispatches a
billable, irreversible message**, so use it deliberately. `number` is one or
more recipients (comma-separated; each is digits with an optional leading `+` —
anything else is rejected; at most 10 per call, and a number given twice gets
one message); `text` is the body, delivered to the command on
**stdin**, never as an argument, so message content can never be parsed as an
option or reach a shell. Returns `{sent, recipients, sim_slot}`. Requires the
`SEND_SMS` permission granted to Termux:API. Limited to 10 calls per hour by
default; change it with `DROIDMCP_SMS_RATE_LIMITS=send_sms=N/h`, or `=off`.

| Argument | Type | Required | Default | Description |
|----------|------|:---:|---------|-------------|
| `number` | string | yes | — | Recipient(s), comma-separated, at most 10. Digits with optional leading `+`. |
| `text` | string | yes | — | Message body (max 4000 characters). |
| `sim_slot` | number | no | — | 0-based SIM slot to send from. |
| `timeout_seconds` | number | no | `15` | Per-call timeout. Max `120`. |

---

### mcp-llm-proxy

Local inference through an Ollama daemon (`pkg install ollama`, then `ollama
serve`). Nothing is generated in this process: each tool is one guarded call to
one Ollama endpoint, with the reply trimmed to the fields an agent can act on.

The daemon address comes from `DROIDMCP_OLLAMA_HOST` and **never** from a tool
argument, so the model being served cannot redirect its own prompts. A bare
`host`, a `host:port` pair, or a full URL are all accepted; the default is
`http://127.0.0.1:11434`, pinned to the IPv4 literal because under Termux and
proot `localhost` frequently resolves to `::1` only, where Ollama is not
listening. At startup the resolved address must be loopback, RFC1918,
link-local or CGNAT — a public address is refused unless
`DROIDMCP_LLMPROXY_ALLOW_REMOTE=1` is set, so prompts never leave the network by
accident. Two more checks back that up: the same rule is re-applied to the
concrete IP at dial time (so a hostname that starts resolving elsewhere is
caught mid-run), and redirects are never followed, because Go replays the
request body on a 307 and a daemon answering with a `Location` header could
otherwise bounce every prompt to an unvetted host.

Dev mode is allowed: the server reads no device data and writes nothing, though
a key is still worth setting on a shared device because generation costs CPU and
battery. The variable is **`DROIDMCP_LLMPROXY_KEY`** — no separator, matching the
`droidmcp-llmproxy` binary rather than the `mcp-llm-proxy` server name. Spelling
it `DROIDMCP_LLM_PROXY_KEY` is not an error: the key is simply not found and the
server starts unauthenticated.

Streaming is off by design (an MCP call returns a single payload), so `generate`
answers once the whole completion is ready. On-device generation is slow —
seconds for a 0.5B model, minutes for larger ones — hence the 300s default
timeout. Every tool accepts `timeout_seconds`, capped at `900`.

**`list_models`** — the models the daemon can actually run, via `GET /api/tags`.
Returns `{count, models:[{name, size_bytes, family, parameter_size,
quantization, modified_at}]}`. Call it first: the `model` argument of the other
tools must match one of these names exactly (tag included).

| Argument | Type | Required | Default | Description |
|----------|------|:---:|---------|-------------|
| `timeout_seconds` | number | no | `15` | Per-call timeout. Max `900`. |

**`generate`** — a single-shot completion via `POST /api/generate` with
`stream: false`. Returns `{model, response, done_reason, prompt_eval_count,
eval_count, total_duration_ms, load_duration_ms, tokens_per_second}`. Sampling
options are only forwarded when you set them, so omitting `temperature` and
`num_predict` leaves each model's own defaults intact rather than overriding
them with zeros. `format` accepts only `json`, which constrains the output to
valid JSON; any other value is rejected before a request is issued.

| Argument | Type | Required | Default | Description |
|----------|------|:---:|---------|-------------|
| `model` | string | yes | — | Model name exactly as reported by `list_models`. |
| `prompt` | string | yes | — | The prompt to complete. |
| `system` | string | no | — | System prompt overriding the one baked into the model. |
| `temperature` | number | no | model default | Sampling temperature. |
| `num_predict` | number | no | model default | Maximum tokens to generate. |
| `format` | string | no | — | Only `json` is accepted; constrains output to valid JSON. |
| `timeout_seconds` | number | no | `300` | Per-call timeout. Max `900`. |

**`embed`** — an embedding vector via `POST /api/embeddings`. Returns `{model,
dimensions, embedding}`. Use an embedding model (`nomic-embed-text`,
`qwen3-embedding`, `mxbai-embed-large`); a chat model usually still answers, but
with vectors that are not meant for similarity search. Set `include_vector:
false` when you only need the dimensions — a few thousand floats is a heavy
payload to push through an agent's context.

| Argument | Type | Required | Default | Description |
|----------|------|:---:|---------|-------------|
| `model` | string | yes | — | Embedding model as reported by `list_models`. |
| `prompt` | string | yes | — | Text to embed. |
| `include_vector` | boolean | no | `true` | Set `false` to return only `{model, dimensions}`. |
| `timeout_seconds` | number | no | `60` | Per-call timeout. Max `900`. |

**`model_info`** — metadata via `POST /api/show`. Returns `{model, family,
families, parameter_size, quantization, context_length, capabilities}`. The
context window is read from the architecture-namespaced key Ollama reports
(`qwen2.context_length`, `llama.context_length`, …), so it works across model
families; check it before sending a long prompt. The raw `modelfile`,
`template`, `parameters` and `license` fields are kilobytes of noise for an
agent and are omitted unless `verbose` is set.

| Argument | Type | Required | Default | Description |
|----------|------|:---:|---------|-------------|
| `model` | string | yes | — | Model name as reported by `list_models`. |
| `verbose` | boolean | no | `false` | Also return the raw modelfile, template, parameters and license. |
| `timeout_seconds` | number | no | `15` | Per-call timeout. Max `900`. |

---

### mcp-automation

Scheduled shell scripts. `create_task` stores a script with a cron expression or
an interval, a scheduler inside the server runs it, and `run_task`,
`task_history` and `delete_task` manage it. Tasks run only while the server
process is up, like every DroidMCP server: keep it alive with `tmux` or
Termux:Boot, and run `termux-wake-lock` so Android does not suspend the CPU
between runs. The scheduler re-reads the wall clock at least every 30 seconds,
so a run that falls due during deep sleep fires within 30 seconds of the device
waking (once, however many slots it slept through).
Runs missed while the server was down are skipped, as cron does; interval tasks
keep their phase across restarts.

A task is code that runs later with nobody watching, so this server is locked
down harder than `mcp-termux`:

- **No dev mode.** It refuses to start without `DROIDMCP_AUTOMATION_KEY` or
  `DROIDMCP_API_KEY`.
- **The allowlist is mandatory.** It refuses to start without
  `DROIDMCP_AUTOMATION_ALLOWLIST`, a comma-separated list of command names
  (`termux-battery-status,jq`) or absolute paths. Scripts do not run in the
  system `sh`: an embedded POSIX/bash-compatible interpreter
  ([mvdan.cc/sh](https://github.com/mvdan/sh)) checks every external command as
  it starts — in pipes, `$(…)`, `<(…)`, background jobs, `eval` and sourced
  files — and stops the script at the first one outside the list. Names resolve
  through the server's `PATH`, not the script's, so `PATH=/tmp/evil:$PATH`
  cannot swap an allowlisted name for another binary, and an absolute path must
  be listed exactly. Builtins (`echo`, `printf`, `test`/`[`, `read`, `cd`,
  `export`, …) always work.
- **No file writes through the shell.** `>`, `>>` and `&>` are refused except
  into `/dev/null`: a redirection is invisible to the allowlist, and writing into
  `~/.bashrc` or `~/.termux/boot/` would run arbitrary commands later. Reading
  with `<` works. To keep output, read it back with `task_history`, or allowlist
  a command such as `tee` on purpose.
- **No variables that load code.** Neither the script nor `env_extra` can hand a
  command `LD_*`, `DYLD_*`, `BASH_ENV`, `ENV`, `BASH_FUNC_*`, `SHELLOPTS` or
  `BASHOPTS`, which could make an allowlisted program run other code. Inherited
  values, such as the `LD_PRELOAD` Termux sets for `termux-exec`, pass through
  unchanged. A script may change its own `PATH`, but its commands get the
  server's.
- **No credentials in the environment.** Scripts and their commands do not see
  the server's variables whose names look like credentials (the ones
  `mcp-termux`'s `read_env` redacts), and `<` cannot read `/proc/<pid>/environ`.
- **Bounded runs.** Each run has a timeout (default 60s, max 1800s) and stdout
  and stderr capped at 256 KiB. When it times out, its task is deleted, or the
  server shuts down, its process group gets SIGTERM and a command still running
  2 seconds later gets SIGKILL. Background jobs belong to the run and are waited
  for within the same timeout.

`create_task` rejects at once what a run would refuse later — a syntax error, a
command named literally that is not allowlisted, a write redirection to a literal
path, a schedule that never fires, a missing `cwd` — so a typo fails when the
task is created rather than at 3 a.m. Anything only known when the script runs
(`$cmd`, `eval`, `> "$file"`) is checked then, and a refusal is recorded in the
task's history with exit code `126`.

Cron expressions use `DROIDMCP_AUTOMATION_TZ` if set, else `TZ`, else Android's
own zone (`getprop persist.sys.timezone`); without that last step a Go binary on
Android would see UTC. `list_tasks` reports the zone in use and every `next_run`
carries its offset — check it after creating the first task.

Tasks live in `DROIDMCP_AUTOMATION_DB` (default
`~/.droidmcp/automation-tasks.json`, mode `0600`), and the newest 20 runs of each,
with the last 4 KiB of output per stream, in a file per task under the
`-history` directory beside it (`automation-tasks-history/`). Every file is
rewritten atomically, and a finished run rewrites only its own task's history. A
corrupt task store stops the server at startup rather than being replaced by an
empty one: move it aside to start fresh. An unreadable history file only loses
that task's past runs. At most 50 tasks.

**`create_task`** — store and schedule a script. Give exactly one of `cron` or
`interval_seconds`. Cron has five fields (minute, hour, day of month, month, day
of week) with numbers, names (`jan`, `mon`), `*`, ranges `a-b`, steps `*/n` or
`a-b/n`, and lists `a,b`; Sunday is `0` or `7`, and when both day fields are
restricted a day matches if either one does, as in classic cron. The macros
`@hourly`, `@daily`, `@weekly`, `@monthly` and `@yearly` are accepted. Returns
the task with its `id` and `next_run`.

| Argument | Type | Required | Default | Description |
|----------|------|:---:|---------|-------------|
| `script` | string | yes | — | Shell script, max 16 KiB. |
| `cron` | string | one of cron/interval | — | Cron expression, e.g. `*/15 * * * *` or `0 8 * * mon-fri`. |
| `interval_seconds` | number | one of cron/interval | — | Run every N seconds, `60`–`31622400` (366 days). The first run is one interval after creation. |
| `name` | string | no | — | Label, max 64 bytes. |
| `cwd` | string | no | home directory | Absolute working directory; must exist. |
| `env_extra` | object | no | — | Extra environment variables (string values). `PATH` and variables that load code (`LD_*`, `BASH_ENV`, …) are refused. |
| `timeout_seconds` | number | no | `60` | Per-run timeout. Max `1800`. |

Example — log the battery level every 15 minutes, with
`DROIDMCP_AUTOMATION_ALLOWLIST=termux-battery-status,jq`:

```json
{"name": "battery", "cron": "*/15 * * * *", "script": "termux-battery-status | jq -r .percentage"}
```

**`list_tasks`** — every task with its script, schedule, `next_run`, `running`
(a run is in progress) and `last_run` (`{trigger, started_at, exit_code, ok}`).
Returns `{time_zone, count, tasks:[…]}`. No arguments.

**`run_task`** — run a task now and wait for it. Returns `{id, trigger,
started_at, duration_ms, exit_code, timed_out, cancelled, error, stdout, stderr,
truncated}` with up to 256 KiB per stream; `error` explains a run that was
stopped (a refused command or redirection). A failed run — non-zero exit,
timeout, refusal — is an error result that still carries the run. Fails if the
task is already running; cancelling the tool call stops the run. The run is
recorded in `task_history` with trigger `manual`.

| Argument | Type | Required | Default | Description |
|----------|------|:---:|---------|-------------|
| `id` | string | yes | — | Task id from `create_task` or `list_tasks`. |

**`delete_task`** — remove a task and its history; a run in progress is stopped.
Returns `{deleted, stopped_running}`.

| Argument | Type | Required | Default | Description |
|----------|------|:---:|---------|-------------|
| `id` | string | yes | — | Task id. |

**`task_history`** — the task's recent runs, newest first, each with `trigger`
(`schedule` or `manual`), `started_at`, `duration_ms`, `exit_code`, `timed_out`,
`error`, and the last 4 KiB of stdout/stderr (`truncated` marks a trimmed
stream). The newest 20 runs are kept per task.

| Argument | Type | Required | Default | Description |
|----------|------|:---:|---------|-------------|
| `id` | string | yes | — | Task id. |
| `limit` | number | no | `20` | Max runs returned. Max `20`. |

### mcp-calendar

Calendar events on a CalDAV account. Termux:API has no calendar commands and
Android's calendar provider is out of an app's reach without root, so the
server talks [CalDAV](https://www.rfc-editor.org/rfc/rfc4791) to the account the
phone's calendar syncs with — through [DAVx⁵](https://www.davx5.com/) or the
provider's own app. An event created here appears on the phone at the next
sync, and one created on the phone is visible here once it has synced up.

**Configuration.** `DROIDMCP_CALDAV_URL` is the CalDAV address; the server
discovers the account's calendars from it (current-user-principal, then the
calendar home). A URL that already names the calendar home, or one calendar,
works too. Credentials go in `DROIDMCP_CALDAV_USERNAME` and
`DROIDMCP_CALDAV_PASSWORD` — use an app password where the provider offers one —
and never in the URL. Some addresses:

| Provider | `DROIDMCP_CALDAV_URL` | Password |
|----------|-----------------------|----------|
| Nextcloud | `https://cloud.example.com/remote.php/dav` | An app password (Settings → Security → Devices & sessions) |
| Fastmail | `https://caldav.fastmail.com/dav/` | An app password with CalDAV access |
| iCloud | `https://caldav.icloud.com` | An app-specific password from appleid.apple.com. iCloud keeps each account's calendars on its own host (`pNN-caldav.icloud.com`); if discovery fails, use that host instead. |
| Radicale | `http://127.0.0.1:5232/` (or its LAN address) | The Radicale user's password |
| Baïkal | `https://dav.example.com/dav.php/` | The Baïkal user's password |

Google Calendar is not supported: its CalDAV endpoint only accepts OAuth.

```bash
export DROIDMCP_CALENDAR_KEY="$(openssl rand -base64 32)"
export DROIDMCP_CALDAV_URL=https://cloud.example.com/remote.php/dav
export DROIDMCP_CALDAV_USERNAME=alice
export DROIDMCP_CALDAV_PASSWORD='app-password'
droidmcp-calendar
```

At startup the server tries the account once and logs how many calendars it
found. When that fails — a phone often boots before it has a network — it logs
a warning and starts anyway; every tool discovers again when called. The
calendar list is then cached for 5 minutes.

**Safeguards.**

- **No dev mode.** It refuses to start over HTTP without
  `DROIDMCP_CALENDAR_KEY` or `DROIDMCP_API_KEY`.
- **The server is fixed.** The address comes only from `DROIDMCP_CALDAV_URL`.
  Tool arguments choose calendars and events on that server; an event `id` must
  be a path inside one of the account's calendars, so a call cannot reach
  another resource on the server.
- **No password in the clear.** Plain `http` is refused unless the host is
  loopback, on the local network or a CGNAT/Tailscale address, and a redirect to another host or scheme is
  not followed.
- **No lost updates.** `update_event` and `delete_event` send the event's ETag
  as `If-Match`, so a change made on the phone or another client after the tool
  read the event is not overwritten; the call fails and asks to retry.
  `create_event` sends `If-None-Match: *` and never replaces an existing event.

**Times.** Arguments take RFC 3339 (`2026-12-01T10:00:00+01:00`), a local time
without offset read in the server's time zone (`2026-12-01T10:00`), or a date
(`2026-12-01`). Results are in the server's time zone: `DROIDMCP_CALENDAR_TZ` if
set, else `TZ`, else Android's own zone; every result reports it in `time_zone`.
All-day events have dates, and `end` is their last day — a two-day event from
the 24th shows `start: 2026-12-24`, `end: 2026-12-25`. Events the server stores
in a named zone (`TZID`) are converted: IANA names, the prefixed forms some
clients write (`/mozilla.org/…/Europe/Madrid`) and the common Windows names
Outlook uses are understood; any other zone is read as the server's time zone.
New events are written in UTC (all-day ones as dates); a changed event keeps the
zone it had.

**Recurring events.** `list_events` and `check_availability` expand recurring
events themselves — `RRULE`, `RDATE`, `EXDATE` and changed single occurrences
(`RECURRENCE-ID`) — so the result does not depend on the server's own expansion.
Each occurrence carries the series' `id` and its `recurrence_id`. A rule so
dense it would take more than 100,000 steps to reach the range (every minute
for years) is cut short and reported in `notes`. `update_event` and
`delete_event` act on the whole series. To change its times, give the new ones
for any occurrence, on that occurrence's day: with a series on Mondays at 10:00,
`start: 2026-12-28T11:00` moves every Monday to 11:00, past ones included.
Deleted occurrences stay deleted, and occurrences moved individually keep their
own times. The days of a series, all-day to timed, and the start of a rule that
sets its own hours (`BYHOUR`, `FREQ=HOURLY`) cannot be changed here; the call
fails and says so.

**`list_calendars`** — the calendars that hold events, with `path`, `name`,
`description`, `color`, `read_only`, and `default` marking where `create_event`
puts an event when no calendar is given. Calendars for tasks only (`VTODO`) are
not listed. Returns `{time_zone, count, calendars}`.

**`list_events`** — the events that meet a range, sorted by start. Returns
`{time_zone, start, end, count, truncated, events, notes}`; each event has `id`,
`calendar`, `uid`, `summary`, `description`, `location`, `start`, `end`,
`all_day`, `status`, and for an occurrence of a series `recurring` and
`recurrence_id`. `notes` lists what could not be read (a calendar, an event)
without failing the call.

| Argument | Type | Required | Default | Description |
|----------|------|:---:|---------|-------------|
| `start` | string | no | now | Range start. |
| `end` | string | no | 7 days after start | Range end; a date covers that whole day. Max range 366 days. |
| `calendar` | string | no | every calendar | Name or path of one calendar. |
| `query` | string | no | — | Keep events whose summary, description or location contains this text (case-insensitive). |
| `max_results` | number | no | `200` | Max `1000`. `truncated` says when more matched. |
| `timeout_seconds` | number | no | `30` | Max `120`. |

**`create_event`** — create an event. A date as `start` makes an all-day event;
a time makes a timed one that ends at `end`, after `duration_minutes`, or an
hour later. Returns `{created, event}`, with the new event's `id`.

| Argument | Type | Required | Default | Description |
|----------|------|:---:|---------|-------------|
| `summary` | string | yes | — | Title. |
| `start` | string | yes | — | Start, or the first day of an all-day event. |
| `end` | string | no | start + 1 hour, or the same day | End, or the last day of an all-day event. Same kind as `start`. |
| `duration_minutes` | number | no | — | Length of a timed event, instead of `end`. |
| `description` | string | no | — | Notes. |
| `location` | string | no | — | Location. |
| `calendar` | string | no | `DROIDMCP_CALENDAR_DEFAULT`, else the first writable calendar | Name or path. A read-only calendar is refused. |
| `timeout_seconds` | number | no | `30` | Max `120`. |

```json
{"summary": "Dentist", "start": "2026-12-02T10:00", "duration_minutes": 45, "location": "Calle Mayor 1"}
```

**`update_event`** — change an event by `id`. Only the fields given change; an
empty `description` or `location` removes it; a new `start` alone keeps the
event's length (in days, for an all-day event). Passing a date where the event
had a time turns it into an all-day event, and the other way round. For a
recurring event, see *Recurring events* above. Returns `{updated, event}`, where
`event` is the first occurrence of a series.

| Argument | Type | Required | Default | Description |
|----------|------|:---:|---------|-------------|
| `id` | string | yes | — | Event id from `list_events` or `create_event`. |
| `summary` | string | no | — | New title (cannot be empty). |
| `start` | string | no | — | New start. In a series, on the day of one of its occurrences. |
| `end` | string | no | — | New end, or last day of an all-day event. |
| `duration_minutes` | number | no | — | New length of a timed event, instead of `end`. |
| `description` | string | no | — | New notes; empty removes them. |
| `location` | string | no | — | New location; empty removes it. |
| `timeout_seconds` | number | no | `30` | Max `120`. |

**`delete_event`** — delete an event (a whole series, for a recurring one), then
read it back to confirm the server no longer has it. Returns `{deleted,
verified, id, summary, calendar, series}`; `verified: false` with a `note` means
the deletion was accepted but could not be read back.

| Argument | Type | Required | Default | Description |
|----------|------|:---:|---------|-------------|
| `id` | string | yes | — | Event id. |
| `timeout_seconds` | number | no | `30` | Max `120`. |

**`check_availability`** — busy and free time in a range. Returns
`{time_zone, start, end, busy, free, free_minutes, truncated, notes}`: `busy`
holds merged blocks with the events in each, `free` the gaps of at least
`min_free_minutes` (at most 500). An event blocks time unless it is cancelled or
marked transparent ("free" in most apps); all-day events only block time when
marked busy (`TRANSP:OPAQUE`), since birthdays and holidays do not fill the day.

| Argument | Type | Required | Default | Description |
|----------|------|:---:|---------|-------------|
| `start` | string | no | now | Range start. |
| `end` | string | no | 24 hours after start | Range end; a date covers that whole day. Max range 62 days. |
| `calendars` | string | no | every calendar | Comma-separated names or paths. |
| `min_free_minutes` | number | no | `30` | Shortest free slot reported, `1`–`1440`. |
| `day_start` / `day_end` | string | no | whole day | Only report free time between these times of day (`HH:MM`, wall clock), e.g. `09:00` and `18:00`. Give both. |
| `timeout_seconds` | number | no | `30` | Max `120`. |

```json
{"start": "2026-12-01", "end": "2026-12-05", "day_start": "09:00", "day_end": "18:00", "min_free_minutes": 60}
```

---

## Recipes

**Read a large log in pages.** `read_file` refuses to buffer a file over
`DROIDMCP_MAX_READ_BYTES` in one shot. Page it: call with `offset: 0,
length: 1000000`, then `offset: 1000000`, and so on; or use `read_file_lines`
with a moving `start`/`end` window when you want line boundaries.

**Find then act.** Use `search_files` with a `pattern` like `*.md` (or a `regex`)
to locate files, then feed the returned relative paths straight back into
`read_file`, `move_file`, or `delete_file`.

**Scrape a JavaScript-populated table.** If `extract_table` returns nothing
because the table is injected after load, add `wait_selector: "table tbody tr"`
so the fetch retries until rows exist, then re-run the extraction.

**Open a PR end to end.** `commit_file` the change onto a branch, `create_pr`
from that `head` into `base`, optionally `review_pr` with `event: "APPROVE"`,
then `merge_pr` with `merge_method: "squash"`.

**Inventory the LAN.** Run `scan_network` once (auto-detects the subnet) to
populate the store, then `list_devices` to see everything and
`get_device_info` with an IP or MAC for a single host. `check_ports` deep-dives
one host's ports.

**Push a notification from an agent.** With `mcp-termux` running and Termux:API
installed, `termux_notification` (title/content) or `termux_toast` (text) surface
messages on the device; `termux_tts_speak` reads text aloud. For a managed flow —
updating or clearing a notification — use `mcp-notifications`: `send_notification`
with a stable `id`, call it again with the same `id` to update, `list_notifications`
to inspect what is showing, and `dismiss_notification` to clear it. Check
`get_dnd_status` first to avoid interrupting Do Not Disturb.

**Thumbnail a media folder.** `list_media` with `recursive: true` (optionally
`types: ["video"]`) enumerates the files; feed each returned `path` into
`thumbnail`, writing to a `thumbs/` destination and passing a `timestamp` to grab
a representative frame from videos. `get_metadata` gives you dimensions and EXIF
for any single file, and `convert_image` / `extract_audio` handle format changes.

**Keep local state in SQLite.** `open_db` a file under root, `execute` your
`CREATE TABLE`, then `execute` inserts with `?` placeholders and an `args` array
(never string-format values into the SQL). Read it back with `query`, inspect the
schema with `list_tables` / `describe_table`, and hand a snapshot to another tool
with `export_csv`.

**Run a daily check.** Start `mcp-automation` with an allowlist that names only
what the job needs, `create_task` with `cron: "0 8 * * *"` and the script, then
`run_task` once to see it work before the first scheduled run. `list_tasks`
shows the `next_run` (check the time zone), and `task_history` keeps the newest
20 runs with their output.

---

## Troubleshooting

| Symptom | Cause and fix |
|---------|---------------|
| Server exits immediately, logs `requires DROIDMCP_ROOT` | `mcp-filesystem`, `mcp-media`, or `mcp-sqlite` was started without `DROIDMCP_ROOT`. Set it to a real directory. |
| Server exits, logs `requires DROIDMCP_..._KEY or DROIDMCP_API_KEY` | `mcp-filesystem`/`mcp-termux`/`mcp-media`/`mcp-sqlite`/`mcp-github`/`mcp-sms`/`mcp-automation`/`mcp-calendar` need a key. Set one; they have no dev mode. |
| Clients get `403 forbidden host` | The request's `Host` header is not loopback. Connect via `localhost`/`127.0.0.1`/`::1`, or add the front-end hostname to `DROIDMCP_ALLOWED_HOSTS`. |
| Server exits, logs `DROIDMCP_PORT out of range` or `not a directory` | Config validation failed. Port must be `1`–`65535`; `DROIDMCP_ROOT` must exist and be a directory. |
| Clients get `401 unauthorized` | A key is configured but the client isn't sending `X-DroidMCP-Key`, or it doesn't match. `/healthz` is exempt, so a working health probe with failing tool calls points at the header. |
| `mcp-github` won't start, `token validation failed` | The token is missing, expired, or lacks scope. Set `GITHUB_TOKEN` (or `GITHUB_APP_TOKEN` / `GITHUB_FINE_GRAINED_TOKEN`). |
| Scraper returns `target is not allowed` / private-range error | SSRF protection blocked a private/loopback URL. Set `DROIDMCP_SCRAPER_ALLOW_PRIVATE=1` only if you trust the deployment. |
| Network tool returns `not in a private network range` | The target is public and `DROIDMCP_NETWORK_ALLOW_PUBLIC` is off. Set it to `1` to allow public targets. |
| `read_file` errors `file exceeds max read size` | The file is larger than `DROIDMCP_MAX_READ_BYTES`. Page it with `offset`/`length`, or raise the cap. |
| Clipboard/termux wrappers fail with a "termux-api not installed" hint | Install `pkg install termux-api` and the Termux:API app, then grant its permissions. |
| `run_command` says a command is `not in DROIDMCP_TERMUX_ALLOWLIST` | The allowlist doesn't include that command. Add it, or set the variable to `*` to allow every program. |
| `mcp-termux` exits, logs `DROIDMCP_TERMUX_ALLOWLIST is not set` | The allowlist is mandatory. List the programs `run_command` may start, set it to `*`, or disable `run_command` with `DROIDMCP_TERMUX_DISABLED_TOOLS=run_command`. |
| A tool returns `rate limit: … retry in …` | The call hit a `DROIDMCP_<SERVER>_RATE_LIMITS` cap, or the built-in 10/h on SMS sending. Wait, or raise or remove the limit (`tool=N/unit`, `tool=off`). |
| Server exits, logs `…_RATE_LIMITS names unknown tool(s)` or `want N/s, N/m, N/h, N/d or off` | A limit names a tool the server doesn't have, or is malformed. The log lists the valid tool names. |
| Server exits, logs `…_DISABLED_TOOLS names unknown tool(s)` | A name in the disabled-tools list does not match a tool of that server (often a typo). The log lists the valid names. |
| A client still connects to port `3000` after upgrading | Since v0.4.0 every server has its own default port (see [Running several at once](#quick-start)). Point the client at the new port or set `DROIDMCP_PORT`. |
| `mcp-media` transform fails with an `ffmpeg not found` hint | `convert_image`/`thumbnail`/`extract_audio` need ffmpeg. Run `pkg install ffmpeg`, or set `DROIDMCP_MEDIA_FFMPEG` to its path. |
| `mcp-sqlite` returns `database … does not exist; call open_db first` | Only `open_db` creates a database; `query`/`execute`/etc. require an existing file. Call `open_db` (or fix the path). |
| `mcp-sqlite` `query` returns `query only runs read statements` | A write statement was sent to `query`. Use `execute` for `INSERT`/`UPDATE`/`DELETE`/DDL. |
| `mcp-sensors` `get_brightness` errors with `cannot read screen brightness` | The device restricts the Android settings provider (Termux:API cannot read brightness at all). The other sensor tools are unaffected. |
| `mcp-sensors` `get_location` times out | A fresh GPS fix needs sky view and can exceed the timeout. Use `request: "last"` for the cached fix, `provider: "network"` for a coarse one, or raise `timeout_seconds`. |
| `mcp-notifications` `list_notifications` returns an empty array, or times out with `did not answer within …` | Termux:API lacks the **Notification Access** permission. Grant it to Termux:API in Android's *Notification access* settings; posting and dismissing still work without it. |
| Granting Termux:API *Notification access* (or another sensitive permission) fails with **Restricted setting** / **App was denied access** | Android 13 and later restrict these settings for apps installed by opening an APK file — a Termux:API APK downloaded from GitHub and opened from a file manager or browser, for example. Open Settings → Apps → Termux:API → ⋮ (top right) → **Allow restricted settings**, confirm with your PIN or fingerprint, then grant the access again. The menu item appears only after Android has refused once. |
| A Termux:API tool fails with `Please grant the following permission to use this command: android.permission.…` | The Termux:API app lacks that permission (SMS, contacts, location, …). Grant it in Android Settings → Apps → Termux:API → Permissions and retry. If Android refuses it as a restricted setting, see the row above. |
| `mcp-clipboard` `get_clipboard` returns empty text with a `note` | Android 10+ lets only the foreground app read the clipboard. Bring Termux to the foreground and read again; the clipboard may not really be empty. |
| `mcp-notifications` `get_dnd_status` errors with `cannot read Do Not Disturb state` | The device restricts the Android settings provider (Termux:API has no DND getter). The other notification tools are unaffected. |
| `mcp-llm-proxy` exits, logs `cannot use the configured Ollama host` | `DROIDMCP_OLLAMA_HOST` is unparseable, uses a scheme other than http/https, or points outside the device/LAN. Fix the value, or set `DROIDMCP_LLMPROXY_ALLOW_REMOTE=1` if a remote daemon is intended. |
| `mcp-llm-proxy` tools return `cannot reach ollama at …` | The daemon is not running or listens elsewhere. Start it with `ollama serve`, check `curl http://127.0.0.1:11434/api/tags`, and point `DROIDMCP_OLLAMA_HOST` at it if the port differs. Under proot use `127.0.0.1`, not `localhost`. |
| `mcp-llm-proxy` `generate` returns `did not answer in time` | The model is too large for the timeout. Raise `timeout_seconds` (max `900`), lower `num_predict`, or use a smaller model. |
| `mcp-automation` exits, logs `requires DROIDMCP_AUTOMATION_ALLOWLIST` | The allowlist is mandatory. Set it to the commands your tasks run, e.g. `DROIDMCP_AUTOMATION_ALLOWLIST=termux-battery-status,jq`. |
| `mcp-automation` exits, logs `task store … is corrupt` | `DROIDMCP_AUTOMATION_DB` is not valid JSON. Move the file aside to start empty (the server will not overwrite it), or restore it from a backup. |
| A task fails with `command "…" is not in DROIDMCP_AUTOMATION_ALLOWLIST` | The script starts a command outside the allowlist (possibly inside `$(…)` or a pipe). Add it to the allowlist and restart the server, or change the script. Builtins such as `echo` and `printf` need no entry. |
| A task fails with `cannot redirect output to …` | Scripts cannot write files with `>`/`>>`. Read the output with `task_history`, or allowlist a command such as `tee` and write through it. |
| A cron task fires at the wrong hour | The server is using another time zone. `list_tasks` shows `time_zone`; set `DROIDMCP_AUTOMATION_TZ` (e.g. `America/Bogota`) and restart. |
| Tasks do not run while the phone is idle | Android suspended Termux. Run `termux-wake-lock` (or start the server from Termux:Boot with a wake lock); runs that fell due while the server was down are skipped, not made up. |
| A server dies with `SIGSYS: bad system call` on its first tool call | The binary was built for `GOOS=linux` (as the v0.3.0 releases were): Android's seccomp filter kills an app that makes a syscall `os/exec` uses. Use a newer release, or rebuild with `make build-arm64` (`GOOS=android`). |
| Network calls fail with `lookup … on [::1]:53: … connection refused` | No DNS server was found: the binary predates v0.4.0, or Termux's `$PREFIX/etc/resolv.conf` is missing. Upgrade, or restore the file with `pkg reinstall resolv-conf`. |
| A LAN hostname does not resolve (e.g. `DROIDMCP_OLLAMA_HOST=desktop.lan`) | On Android the servers ask the public resolvers in `$PREFIX/etc/resolv.conf` (see [DNS on Android](#how-the-servers-work)). Use the host's IP address, or put your router in that file. |
| `scan_network` errors `could not detect the local subnet` | Android 11+ hides network interfaces from apps, and the Wi-Fi fallback needs `termux-api` and a Wi-Fi connection. Install it, connect, or pass `subnet` explicitly. |
| Can't reach a server from another machine | By design: the listener is bound to `127.0.0.1`. Front it with a reverse proxy or port-forward, and read [`security.md`](security.md) before exposing it. |

For anything security-related — exposure, keys, TLS, the full threat model —
see [`security.md`](security.md).
| `mcp-calendar` exits, logs `must use https for a server outside the local network` | `DROIDMCP_CALDAV_URL` is plain `http` to a public host, which would send the password in the clear. Use the provider's `https` address. |
| `mcp-calendar` logs `CalDAV account not reachable yet` or tools return `CalDAV discovery … failed` | The URL, credentials or network are wrong. A `401` means the username or (app) password; a `404` usually means the URL is not the DAV root — use the one in the [provider table](#mcp-calendar), or a calendar's own URL. |
| `update_event`/`delete_event` say `the event changed on the server after it was read` | The event was edited elsewhere (the phone synced, another client) between the read and the write. List it again and retry. |
| An event created with `create_event` does not show on the phone | The phone has not synced yet. Sync the account in DAVx⁵ (or the provider's app); check that the calendar is enabled there. |
| Event times are off by some hours | The server is using another time zone. Every result shows `time_zone`; set `DROIDMCP_CALENDAR_TZ` (e.g. `Europe/Madrid`) and restart. |
