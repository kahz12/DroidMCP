# Changelog

Notable changes to DroidMCP. Versions follow the git tags; each tagged release
ships one ARM64 binary per server plus a cosign-signed `SHA256SUMS`.

## [0.4.3] — 2026-12-23

Fixes from a second review of the whole codebase, most of them in what the
servers hand to the programs they run and in `mcp-calendar`'s recurring events.

### Security

- Go 1.26.12. govulncheck reported three vulnerabilities reachable from the
  servers in the `net/http` of Go 1.26.11: GO-2026-7049, GO-2026-7051 and
  GO-2026-7052.
- Programs started by any server no longer inherit the variables whose names
  look like credentials (`DROIDMCP_*_KEY`, `GITHUB_TOKEN`, …). `read_env`
  redacted them, but an allowlisted `env`, or `echo "$GITHUB_TOKEN"` in an
  `mcp-automation` script, returned them to the model. Scripts cannot read
  `/proc/<pid>/environ` through a redirection either.
- `env_extra`, in `run_command` and `create_task`, refused only `LD_*` and
  `DYLD_*`. `BASH_ENV`, `ENV`, `BASH_FUNC_*`, `SHELLOPTS`, `BASHOPTS` and `PATH`
  also make an allowlisted shell script run other code, and are refused too.
- `install_pkg` accepts only the name of a package. A path to a local `.deb`
  ran its install scripts outside the allowlist, and a name ending in `-` made
  apt remove the package.
- `mcp-media` refuses playlists and scripts as sources (`.m3u8`, `concat`, …):
  ffmpeg opened the files they name, also outside `DROIDMCP_ROOT`.
- `mcp-sqlite`: a UTF-8 byte order mark hid `ATTACH DATABASE` and
  `VACUUM … INTO` from the check that refuses them.
- `send_sms` and `termux_sms_send` take at most 10 recipients per call, since
  the rate limit counts calls and every recipient is a billed message. A number
  given twice gets one message.

### Fixed

- `mcp-calendar`:
  - `update_event` with a new `start` for a later occurrence of a series moved
    the whole series there, and the occurrences before it were lost. The series
    now takes the new time of day and keeps its days.
  - Changing the time of a series brought back the occurrences deleted from it
    and duplicated the ones changed individually, and could drop the last one.
  - One event that could not be parsed hid every other event of its calendar;
    it is now reported in `notes`.
  - All-day events at the edges of a range could be missing, and so could the
    last day of a series whose `UNTIL` is a date or has no zone, west of UTC.
- `mcp-media`: a failed conversion destroyed the file that was already at
  `destination`. ffmpeg now writes to a temporary file that takes its place only
  when the run succeeds, and a run that produces nothing is an error.
- `mcp-sqlite`:
  - Of several columns with the same name, as in a `JOIN`, only the last one was
    returned.
  - Dates came back rewritten (`2026-01-05` as `2026-01-05T00:00:00Z`), so using
    one in a `WHERE` found nothing. They are returned as they are stored.
  - An `execute` that failed between `BEGIN` and `COMMIT` left its transaction
    open: later writes reported success and were lost on restart. It is now
    rolled back.
- `mcp-automation`: in time zones that change their clocks, computing the next
  run of some cron schedules never ended. Interval tasks no longer run late by
  the time the phone spent suspended.
- `mcp-automation`: a script with a `<(…)` that its command never opened hung
  past its timeout and kept the server from shutting down.
- `mcp-scraper`: pages that are not in UTF-8 came out garbled; the text of
  neighbouring cells and blocks was joined (`202415`); and `extract_table` left
  out the `<th>` that starts a row, shifting the other cells.
- `search_sms` with a sender's name (`BBVA`) matched every message, and one with
  digits in it (`INFO24`) matched other people's numbers; names are compared as
  text. `get_contact` with a `number` that has no digits is refused.
- `search_files` and recursive `list_media` found nothing in a directory that is
  a symlink, such as Termux's `~/storage/shared`.
- A command that ends well and leaves a daemon running was reported as failed.
- `duration_minutes` and `interval_seconds` sent as `null`, as some clients do
  with an omitted argument, were read as zero and refused.
- `mcp-github`: `labels` in `create_issue` and `label_issue` declares the type of
  its items; some clients refuse a tool without it.

### Upgrading

- **Building from source needs Go 1.26.12 or later.** Termux ships 1.27.3; run
  `pkg upgrade golang` if yours is older.
- **Tasks and commands that need a credential** from the server's environment no
  longer see it. Have the script read it from a file, or pass it in `env_extra`
  (stored in plain text for `mcp-automation` tasks).
- **`env_extra` with `PATH`** is refused; set it in the server's environment. In
  a script, a changed `PATH` no longer reaches the commands it starts.
- **`convert_image`, `thumbnail` and `extract_audio`** no longer return
  `partial_output_removed`: a failed run leaves nothing to remove.
- **`query` and `export_csv`**: repeated columns are named `id`, `id_2`, …, and
  dates have the format they are stored in.
- **`update_event`** no longer changes the days of a recurring event, nor turns
  it from all-day to timed; the call fails and says why.
- **`mcp-automation` scripts** follow Bash in two more cases: `cmd | read x` no
  longer sets `x` (use `x=$(cmd)`), and an unquoted backslash is removed from
  assignments and redirections (`x='a\b'` keeps it).

## [0.4.2] — 2026-12-01

A new server, `mcp-calendar`, and the fixes from a review of the whole
codebase, all tested on a real device (Android 15, Termux): the native test
suite, and the release binaries against the real Termux:API.

### Added

- **`mcp-calendar`** (port `3014`): calendar events on a CalDAV account —
  Nextcloud, Radicale, Baïkal, iCloud, Fastmail — the same account the phone's
  calendar syncs with through DAVx⁵ or the provider's app, so an event created
  here appears on the phone at its next sync. Tools: `list_calendars`,
  `list_events`, `create_event`, `update_event`, `delete_event` and
  `check_availability`. Recurring events are expanded on the device (`RRULE`,
  `RDATE`, comma-separated `EXDATE`, changed occurrences), so results do not
  depend on the server. Changes and deletions are conditional on the event's
  ETag, so an edit made on the phone in between is never overwritten.
  Configured with `DROIDMCP_CALDAV_URL`, `DROIDMCP_CALDAV_USERNAME` and
  `DROIDMCP_CALDAV_PASSWORD`; there is no dev mode, plain `http` is accepted
  only on loopback, private and CGNAT/Tailscale addresses, and redirects to
  another host are not followed. Google Calendar is not supported: its CalDAV
  requires OAuth. See the [usage guide](docs/usage.md#mcp-calendar).

### Security

- `mcp-termux`'s allowlist matched a path by its basename: with `ls` allowed,
  any executable file named `ls`, anywhere, could be run. A path is now allowed
  only when it is listed itself or when it is the file a listed name resolves
  to in the server's `PATH`; relative paths are refused.
- `mcp-sqlite` passed database paths to the driver as plain file names, and the
  driver reads parameters after a `?`: `db: "x?y.db"` opened `x`, a path the
  symlink check never saw. Paths now reach SQLite as escaped `file:` URIs.
- `mcp-scraper` followed `HTTP_PROXY`/`HTTPS_PROXY`. Through a proxy the
  dial-time SSRF check saw the proxy instead of the target (and refused a
  local proxy outright). The variables are now ignored.
- API keys are compared as SHA-256 digests, so the comparison time no longer
  depends on the key's length.

### Fixed

- `mcp-sqlite`: after a database file was deleted or replaced, the cached
  connection kept using the old file. `open_db` answered `created: true`
  without creating anything, and every other tool asked to call `open_db`,
  until the server was restarted.
- `read_file_lines` ignored `DROIDMCP_MAX_READ_BYTES` and returned files of
  any size.
- A FIFO under the root blocked `read_file`, `read_file_lines`, `copy_file`,
  `get_metadata`, the ffmpeg tools and the SQLite tools forever; anything but
  a regular file is now refused.
- `copy_file` failed on a read-only directory, leaving an empty copy behind.
- `search_files` and recursive `list_media` answered "no matches" for a
  directory that does not exist.
- `mcp-clipboard` did not enforce its timeout while Termux:API's helper kept
  running. Every server now runs external programs in their own process group
  and stops the whole group on timeout: a stuck Termux:API call, such as
  `list_notifications` without Notification Access, returns on time and leaves
  no process behind.
- `check_ports` reported ports it had no time to probe as closed; they are now
  `unchecked`, with a `note`. A `scan_network` cut short by its timeout keeps
  its MAC addresses and its "capped" note.
- `mcp-github` waited one more backoff after its last failed retry, and sent
  missing dates as `0001-01-01T00:00:00Z`.
- `termux_location` accepted `request: "updates"`, which never returns.
  `termux_sms_send` had no body limit; it has `send_sms`'s 4000 characters.
- `search_sms` with `limit: 0` used 10 messages instead of 100.

### Changed

- `mcp-automation` keeps each task's run history in its own file, under a
  `-history` directory beside the task store, and no longer rewrites the store
  on every scheduler tick: a finished run rewrites only its own task's history.
- `mcp-scraper` sends a single request for concurrent calls on the same page.
- `mcp-github` and `mcp-scraper` return compact JSON, like the other servers.
- The `list_notifications` timeout error and the troubleshooting guide explain
  the restricted-settings block of Android 13 and later: a Termux:API installed
  by opening its APK file gets no Notification Access until *Allow restricted
  settings* is used in its app info.
- Shared code that every server had its own copy of — running external
  programs, the Termux:API checks, JSON results — lives in `internal/`.
- New dependencies, for `mcp-calendar`: `emersion/go-webdav`, `emersion/go-ical`
  and `teambition/rrule-go`.

### Upgrading

- **`DROIDMCP_TERMUX_ALLOWLIST`**: an entry with a relative path (`bin/tool`)
  now stops the server at startup; list a command name or an absolute path. A
  call naming a path that is not the listed program — `/system/bin/ls` when
  `ls` resolves to Termux's — is refused; call it by name, or list that path.
- **`mcp-scraper` behind a proxy**: `HTTP_PROXY` and `HTTPS_PROXY` no longer
  apply.
- **`mcp-automation`** moves the run history out of the task store the first
  time it starts. Going back to v0.4.1 afterwards keeps the tasks but not
  their history.
- **`check_ports`** results gain the `unchecked` and `note` fields.

## [0.4.1] — 2026-11-11

Security and correctness fixes found by govulncheck and by running every
server on a real device (Android 15, Termux) with an MCP client.

### Security

- Go 1.26.11 and `golang.org/x/net` v0.62.0. govulncheck reported 12
  vulnerabilities reachable from the servers: eleven in the standard library
  of Go 1.26.8 (`net/http`, `net/textproto`, `crypto/tls`, `crypto/x509`) and
  GO-2026-6860 in `x/net`. Dependabot did not propose `x/net` because it is an
  indirect dependency.
- Error messages from `mcp-filesystem`, `mcp-media` and `mcp-sqlite` name
  paths relative to `DROIDMCP_ROOT`. They used to carry the absolute path,
  disclosing where the root lives on the device (OS errors and ffmpeg's
  stderr alike).
- `delete_file` refuses the root itself: `path: "."` with `recursive: true`
  removed the whole root, leaving the server without its sandbox.
  `move_file` refuses to move the root too.

### Fixed

- **Termux:API refusals were reported as successes.** Termux:API prints a
  missing permission (`{"error": …}`) or a failed endpoint (`{"API_ERROR": …}`)
  as JSON with exit status 0, so:
  - `send_sms`, `termux_sms_send` and `send_notification` reported a message
    as sent when Termux:API had refused it;
  - `list_sms`, `get_location` and the other sensor tools returned the error
    document as a result;
  - `search_sms` and the contacts tools failed with a JSON parse error that
    hid the cause.

  Every Termux:API tool now fails with the API's message and, for a
  permission, where to grant it (`internal/termuxapi`). `run_command` is
  unchanged: arbitrary programs may print such JSON.
- `list_notifications` without Notification Access timed out with no
  explanation; the error now says which access to grant.
- `get_clipboard`: Android 10+ hands an empty clipboard to a background
  reader, with no error. An empty read now carries a `note` saying it does not
  prove the clipboard is empty, and `set_clipboard` documents that the previous
  content usually cannot be restored.
- `delete_file` with `recursive: true` reported a path that does not exist as
  deleted.
- `move_file` failed when the destination's directory did not exist; it now
  creates it, as `write_file` and `copy_file` do. Moving a directory into its
  own subtree is refused before anything is created.

### Changed

- Releases sign `SHA256SUMS` with a Sigstore bundle,
  `SHA256SUMS.sigstore.json`, instead of `SHA256SUMS.sig` and
  `SHA256SUMS.pem`. The release job uses cosign v3 (cosign-installer v4), which
  refuses the old two-file output; see
  [Verifying a release](docs/security.md#verifying-a-release).
- The READMEs show screenshots of the servers running on a real device.

### Upgrading

- **Verifying a release** now takes `--bundle SHA256SUMS.sigstore.json`; the
  two-file command still works for v0.4.0 and earlier.
- **Building from source needs Go 1.26.11 or later.** Termux ships 1.27.3; run
  `pkg upgrade golang` if yours is older.
- Clients that read a Termux:API error document out of a successful result
  now get an error result with the same message instead.

## [0.4.0] — 2026-10-20

### Added

- **Streamable HTTP transport** at `/mcp` on every server — the transport of the
  current MCP specification. The legacy HTTP+SSE endpoints (`/sse`, `/message`)
  keep working on the same port, behind the same key.
- **stdio transport** with `DROIDMCP_TRANSPORT=stdio`: the client launches the
  binary and talks to it over stdin/stdout, with no port, no listener and no
  key. Meant for Claude Code or Gemini CLI running in Termux on the device.
- `DROIDMCP_<SERVER>_DISABLED_TOOLS` on every server: the listed tools are
  removed before the server starts, so clients can neither list nor call them
  (e.g. `DROIDMCP_TERMUX_DISABLED_TOOLS=termux_sms_send`). An unknown name stops
  the server and lists the valid ones, so a typo cannot leave a tool enabled.
- `DROIDMCP_<SERVER>_RATE_LIMITS` on every server and transport: caps such as
  `send_sms=3/h` or `*=120/m` (the whole server) over a sliding window. A call
  over the limit is not run and returns an error result saying when to retry.
  An unknown tool name or bad syntax stops the server at startup.
- `SECURITY.md` with the reporting process and scope, and a
  [Verifying a release](docs/security.md#verifying-a-release) section with the
  exact `cosign verify-blob` command (the README already pointed there).
- CI: `govulncheck` gates releases alongside test, lint and gosec; every push and
  PR cross-compiles android/arm64; Dependabot proposes Go module and Actions
  updates weekly.
- Four servers that had not been in a release yet (v0.3.0 shipped ten):
  - `mcp-contacts` — read-only address book: search, details, JSON/vCard export.
  - `mcp-sms` — list, search and send SMS. No dev mode.
  - `mcp-llm-proxy` — on-device models through a local Ollama daemon.
  - `mcp-automation` — scheduled shell scripts (cron or interval) under a
    mandatory command allowlist. No dev mode.

### Security

- SMS sending is capped at 10 messages per hour by default (`send_sms` in
  `mcp-sms`, `termux_sms_send` in `mcp-termux`): the messages are billable and
  irreversible, so a runaway agent is stopped even when nothing was configured.
- The server warns at startup when the API key is shorter than 16 characters.
  Failed key attempts are deliberately not rate limited: every client is
  `127.0.0.1`, so a lockout would let any local app lock the real client out.
- `mcp-termux` no longer allows every command by default.
  `DROIDMCP_TERMUX_ALLOWLIST` is mandatory; allowing every program takes an
  explicit `*`, which logs a warning. No allowlist is needed when `run_command`
  is disabled.
- `mcp-termux`'s `termux_sms_send` validates recipients and passes the body on
  stdin, as `mcp-sms` does. A malformed "number" used to reach
  `termux-sms-send` as-is.
- `mcp-termux`'s `read_env` replaces the values of credential-looking variables
  (`GITHUB_TOKEN`, `DROIDMCP_*_KEY`, …) with `[REDACTED]`. It used to hand the
  server's own secrets to the calling model.
- `golang.org/x/net` v0.60.0, fixing five advisories in v0.59.0 (none reachable
  from DroidMCP's code, per govulncheck).
- CI pins third-party actions to commit SHAs and golangci-lint / gosec to exact
  versions; `gosec` used to run from its `master` branch.
- A browser `Origin` header, when present, must name a loopback host (or one in
  `DROIDMCP_ALLOWED_HOSTS`), as the Streamable HTTP specification requires.
- `filesystem`, `media` and `sqlite` refuse to start with `DROIDMCP_ROOT=/`.
- Path containment lives in one package, `internal/pathsec`, and now follows
  dangling symlinks: a link inside the root pointing outside it could let
  `write_file`, `copy_file`, ffmpeg output or `open_db` create files outside the
  root.
- `mcp-sqlite` rejects `ATTACH DATABASE` and `VACUUM … INTO` in `query`,
  `execute` and `export_csv`; both read or write a file path taken from the SQL.
- `mcp-media` rejects `%` in output names: ffmpeg's image2 muxer expanded `%d`
  and could overwrite other files.

### Fixed

- **Release binaries crashed in Termux** (`SIGSYS: bad system call`) on the
  first tool that runs a command, v0.3.0 included. They were built for
  `GOOS=linux`, whose `exec.LookPath` calls `faccessat2`, and Android's seccomp
  filter kills any app that does. Releases are now built for `GOOS=android`.
  Binaries built in Termux were not affected.
- **DNS failed in the release binaries**: Android has no `/etc/resolv.conf`, so
  Go asked `localhost:53`. Servers now fall back to Termux's
  `$PREFIX/etc/resolv.conf`, and `network_info` lists those servers.
- `mcp-automation` follows `TZ` in android builds too, where Go's `time.Local`
  is always UTC.
- `scan_network` without `subnet` failed on Android 11+, which hides network
  interfaces from apps. It now scans the `/24` around the Wi-Fi address from
  Termux:API, and says so in `note` (`network_info` too).
- `copy_file` truncated the source when copying a file onto itself, including
  through a hard link. Recursive copies into the source itself or one of its
  ancestors, through symlink aliases, onto FIFOs, or that left 0777 files behind
  are fixed too.
- `export_csv` writes to a temporary file, syncs it and renames it into place,
  so an error mid-query no longer replaces an existing file with a truncated CSV.
- `timeout_seconds`: very large values could overflow `time.Duration` in nine
  servers. One helper, `core.TimeoutArg`, now clamps before converting.
- SQLite: `float64` values outside the `int64` range are no longer bound as
  wrong integers.
- Scraper cache: hits respect the size limit and `wait_selector`, cached bodies
  share a 32 MiB budget, response headers are capped at 64 KiB, and
  `wait_interval_ms` is capped at 30 s.
- GitHub retries: a huge `Retry-After` is clamped before it is multiplied.
- `make install` copies into `$(PREFIX)/bin` (Termux sets `PREFIX`; override it
  elsewhere) instead of a hard-coded Termux path.
- Docs: fourteen servers, not thirteen; `mcp-scraper` runs on `net/http` +
  goquery (colly was dropped long ago, cobra never used); `mcp-media` and
  `mcp-sqlite` also require `DROIDMCP_ROOT`; every Termux:API server is listed
  as needing the `termux-api` package; `create_issue`'s `labels` argument and
  the roadmap's tool tables were incomplete.
- Build: the build loops stop at the first error, and `SHA256SUMS` no longer
  lists the per-binary `.sha256` files that are deleted afterwards.

### Changed

- Every server has its own default port, `3000`–`3013` (the table in the
  README); all of them used to default to `3000`.
- Client setup docs corrected. Claude Code reads MCP servers from
  `~/.claude.json` and `.mcp.json` (written by `claude mcp add`), not from
  `~/.claude/settings.json`; Gemini CLI uses `httpUrl` (Streamable HTTP) or `url`
  (SSE), not `uri`.
- Internal: `core.DroidServer.ServeSSE(port)` became `Serve(cfg)`, which picks
  the transport, and `config.LoadConfig()` takes the server name.
- `mark3labs/mcp-go` 0.48.0 → 1.3.0.

### Upgrading

- **mcp-termux will not start** until `DROIDMCP_TERMUX_ALLOWLIST` is set. List
  the programs `run_command` needs, or set it to `*` to keep the old
  allow-everything behavior.
- **SMS sending is capped at 10 per hour.** For more, set e.g.
  `DROIDMCP_SMS_RATE_LIMITS=send_sms=60/h` (or `DROIDMCP_TERMUX_RATE_LIMITS`
  for `termux_sms_send`), or `=off`.
- **Default ports moved.** A server other than `mcp-filesystem` started without
  `DROIDMCP_PORT` now listens on its own port (e.g. `mcp-github` on `3001`), not
  on `3000`. Update the client URL or set `DROIDMCP_PORT`.
- Point clients at `http://localhost:<port>/mcp`. `/sse` still works.
- **Cross-compiling yourself?** Build for `GOOS=android` (`make build-arm64`
  does). A `GOOS=linux` binary is killed in Termux on its first tool call.
- If you configured Claude Code from the previous README snippet, register the
  server again with `claude mcp add` (see the
  [usage guide](docs/usage.md#talking-to-a-server)).

## Earlier releases

[v0.3.0](https://github.com/kahz12/DroidMCP/releases/tag/v0.3.0),
[v0.2.0](https://github.com/kahz12/DroidMCP/releases/tag/v0.2.0) and
[v0.1.0](https://github.com/kahz12/DroidMCP/releases/tag/v0.1.0) are described
on their GitHub release pages.

[0.4.3]: https://github.com/kahz12/DroidMCP/compare/v0.4.2...v0.4.3
[0.4.2]: https://github.com/kahz12/DroidMCP/compare/v0.4.1...v0.4.2
[0.4.1]: https://github.com/kahz12/DroidMCP/compare/v0.4.0...v0.4.1
[0.4.0]: https://github.com/kahz12/DroidMCP/compare/v0.3.0...v0.4.0
