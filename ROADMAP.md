# DroidMCP Roadmap

> Native MCP servers for Android/Termux — ARM64 binaries with zero external dependencies.
> **Stack:** Go · Streamable HTTP · SSE · stdio · Monorepo · Target: Android ARM64

---

## Overview

DroidMCP is a collection of MCP (Model Context Protocol) servers designed to run
natively on Android through Termux. No Node.js, no Python, no dependencies —
just a binary that works.

```
Claude Code / Gemini CLI
        |
        | MCP over Streamable HTTP · SSE · stdio
        v
  DroidMCP Server  <-- runs on Termux (Android)
        |
   +----+--------------------+
   v    v                    v
 Files  GitHub            Scraper ...
```

---

## Tech Stack

| Component        | Technology                                   |
|------------------|----------------------------------------------|
| Language         | Go (pure Go, `CGO_ENABLED=0`)                |
| MCP Transport    | Streamable HTTP · SSE · stdio                |
| MCP SDK          | `mark3labs/mcp-go`                           |
| GitHub API       | `google/go-github`                           |
| Scraping         | `net/http` + `PuerkitoBio/goquery`           |
| SQLite           | `modernc.org/sqlite`                         |
| Task scripts     | `mvdan.cc/sh` (embedded shell interpreter)   |
| CalDAV           | `emersion/go-webdav` + `emersion/go-ical`    |
| Config           | `spf13/viper` (environment variables only)   |
| Build target     | `GOOS=android GOARCH=arm64`                  |
| Structure        | Monorepo                                     |

---

## Repository Structure

```
DroidMCP/
├── cmd/                  one MCP server per directory, each a main package:
│                         filesystem, github, scraper, termux, network,
│                         clipboard, media, sqlite, sensors, notifications,
│                         contacts, sms, llmproxy, automation, calendar
├── internal/
│   ├── core/             shared server: transports, auth, Host/Origin guard, /healthz
│   ├── config/           DROIDMCP_* settings, per-server default ports
│   ├── logger/           slog with credential redaction
│   ├── pathsec/          containment of paths in DROIDMCP_ROOT
│   ├── proc/             running external programs (timeouts, capped output)
│   ├── phone/            SMS recipient and message rules
│   ├── dnsconf/          DNS via Termux's resolv.conf where Android has none
│   ├── localtz/          the time zone Android is set to
│   ├── termuxapi/        Termux:API wrappers: missing package, error documents
│   └── buildinfo/        version stamped at build time
├── scripts/
│   └── build-arm64.sh
├── docs/                 usage guide (EN/ES), security, Termux setup
├── .github/
│   ├── workflows/build.yml
│   └── dependabot.yml
├── Makefile
├── go.mod
├── CHANGELOG.md
├── CONTRIBUTING.md
├── SECURITY.md
├── ROADMAP.md
└── README.md (+ README.es.md)
```

---

## PHASE 0 — Foundation
> **Goal:** Functional repo with shared core and ARM64 build pipeline

### Initial Setup
- [x] Create `DroidMCP` repo on GitHub
- [x] Install Go on Termux (`pkg install golang`)
- [x] Initialize monorepo with `go mod init github.com/kahz12/droidmcp`
- [x] Define code conventions and folder structure

### Shared Core `internal/`
- [x] `internal/core/server.go` — Reusable MCP base server with HTTP/SSE
- [x] Streamable HTTP transport at `/mcp` (current MCP spec) alongside the legacy SSE endpoints, plus `DROIDMCP_TRANSPORT=stdio` for clients running on the device
- [x] Per-server default ports (`3000`–`3014`) and `DROIDMCP_<SERVER>_DISABLED_TOOLS` to switch off individual tools on any server
- [x] `DROIDMCP_<SERVER>_RATE_LIMITS`: sliding-window caps on tool calls, per tool or per server, on every transport; SMS sending capped at 10/h by default
- [x] `internal/logger/logger.go` — Shared structured logger
- [x] `internal/config/config.go` — Environment variable config loader
- [x] `internal/dnsconf` — DNS through Termux's `$PREFIX/etc/resolv.conf` for binaries without cgo, since Android has no `/etc/resolv.conf`

### Build Pipeline
- [x] `scripts/build-arm64.sh` — Compiles all binaries for ARM64
- [x] `Makefile` — Commands: `build`, `test`, `clean`, `install`
- [x] `.github/workflows/build.yml` — CI/CD: auto build + release on each tag
- [x] Supply chain: SHA-pinned third-party actions, pinned lint/gosec versions, `govulncheck`, android/arm64 build on every PR, Dependabot
- [x] Release binaries built for `GOOS=android`: a `linux` build is killed by Android's seccomp filter on its first `exec.LookPath`
- [x] Test suite run on a real device inside Termux (Android 15), not only on Linux CI

---

## PHASE 1 — mcp-filesystem
> **Goal:** First functional MCP — expose Android directories to Claude Code / Gemini CLI

### MCP Tools
| Tool              | Description                          |
|-------------------|--------------------------------------|
| `read_file`       | Read file contents                   |
| `read_file_lines` | Read a range of lines                |
| `write_file`      | Write/create a file                  |
| `list_directory`  | List directory contents              |
| `stat`            | File metadata (size, mode, mtime, owner) |
| `search_files`    | Search files by name or pattern      |
| `delete_file`     | Delete a file                        |
| `move_file`       | Move or rename a file                |
| `copy_file`       | Copy a file or directory tree        |

### Tasks
- [x] Implement each tool with robust error handling
- [x] Respect Android permissions (scoped storage)
- [x] Configure root directory via `DROIDMCP_ROOT` env var
- [x] Unit tests for each tool
- [x] Documentation: `docs/setup-termux.md`
- [x] Integration guide for Claude Code and Gemini CLI

---

## PHASE 2 — mcp-github
> **Goal:** Full GitHub operations from Android without Node or npm

### MCP Tools
| Tool              | Description                          |
|-------------------|--------------------------------------|
| `list_repos`      | List user repositories               |
| `get_repo`        | Detailed repo info                   |
| `fork_repo`       | Fork a repository                    |
| `list_branches`   | List branches                        |
| `list_tags`       | List tags                            |
| `list_releases`   | List releases                        |
| `list_commits`    | List commits                         |
| `get_commit`      | Get one commit by SHA or ref         |
| `create_issue`    | Open an issue                        |
| `list_issues`     | List issues from a repo              |
| `comment_issue`   | Comment on an issue or PR            |
| `close_issue`     | Close an issue                       |
| `label_issue`     | Add or replace labels                |
| `get_pr`          | Get pull request details             |
| `create_pr`       | Create a Pull Request                |
| `review_pr`       | Approve, request changes or comment  |
| `merge_pr`        | Merge a Pull Request                 |
| `commit_file`     | Commit a file                        |
| `get_file`        | Read a file from the repo            |
| `search_code`     | Search code across GitHub            |
| `search_issues`   | Search issues and PRs                |

### Tasks
- [x] Auth via `GITHUB_TOKEN` (Personal Access Token)
- [x] Integrate `google/go-github`
- [x] Rate limiting handler
- [x] Tests with GitHub API mock — every tool covered against an `httptest` GitHub, with the outgoing request asserted for each of the nine write operations (a wrong verb, branch or head/base would ship a real mutation to the wrong place)
- [x] Documentation and examples

---

## PHASE 3 — mcp-scraper
> **Goal:** Lightweight scraping without Chromium or Playwright — native ARM64

### MCP Tools
| Tool               | Description                              |
|--------------------|------------------------------------------|
| `fetch_page`       | Fetch HTML from a URL                    |
| `extract_text`     | Extract clean text from a page           |
| `extract_links`    | Extract all links from a page            |
| `search_in_page`   | Search for text or pattern in a page     |
| `extract_table`    | Extract HTML tables as JSON              |
| `extract_metadata` | Extract title, description, og:*, twitter:* |

### Tasks
- [x] Integrate `goquery` (first on top of `gocolly/colly`, later replaced by a plain `net/http` client that applies the SSRF checks on every dial)
- [x] Configurable user-agent
- [x] Rate limiting and timeout handling
- [x] Basic custom headers support
- [x] Documentation with real-world use cases

---

## PHASE 4 — mcp-termux
> **Goal:** Give Claude hands inside Termux itself

### MCP Tools
| Tool              | Description                          |
|-------------------|--------------------------------------|
| `run_command`     | Execute a command in Termux          |
| `install_pkg`     | Install a package with pkg           |
| `list_pkgs`       | List installed packages              |
| `read_env`        | Read environment variables           |
| `get_storage`     | Get available storage info           |
| `termux_*`        | Termux:API wrappers: battery, location, notification, toast, sms_send, tts_speak |

### Tasks
- [x] Security sandbox — whitelist of allowed commands
- [x] Configurable timeout per command
- [x] Log all executed commands
- [x] Documentation on risks and secure configuration

---

## PHASE 5 — mcp-network (DroidNet Integration) [DONE]
> **Goal:** Integrate DroidNet Sentinel capabilities as an MCP
> Implemented in pure Go, no Scapy/DroidNet subprocess needed

### MCP Tools
| Tool               | Description                              |
|--------------------|------------------------------------------|
| `scan_network`     | Scan devices on local network            |
| `check_ports`      | Port scan a device                       |
| `nslookup`         | Forward DNS lookup                       |
| `reverse_dns`      | Reverse DNS lookup                       |
| `traceroute`       | Trace path to a host                     |
| `network_info`     | Gateway, DNS servers, interfaces, subnet |
| `get_device_info`  | Detailed info about a known device       |
| `list_devices`     | List all known devices                   |

### Tasks
- [x] Pure Go implementation (no Scapy/DroidNet subprocess needed)
- [x] `scan_network` + `check_ports` with private-target guard (`DROIDMCP_NETWORK_ALLOW_PUBLIC` opt-in)
- [x] DNS, traceroute, and network info tools with unit tests
- [x] Subnet auto-detection on Android 11+, which hides interfaces from apps: the `/24` around the Wi-Fi address from `termux-wifi-connectioninfo`, flagged in `note`
- [x] Persistent device inventory (`scan_network` feeds it; `get_device_info` / `list_devices` read it), path via `DROIDMCP_NETWORK_DB`
- [x] Documentation on requirements and scoping (`docs/security.md`)

---

## PHASE 6 — Polish & Community
> **Goal:** Project ready for open source community

- [x] Complete README in English (includes Claude Code / Gemini CLI integration)
- [x] Spanish translation of the README (`README.es.md`)
- [x] Core documentation in `docs/` (`setup-termux.md`, `security.md`)
- [x] Dedicated usage guides in `docs/` (`usage.md` + `usage.es.md`): full tool-by-tool reference, config, recipes, troubleshooting
- [ ] Demo video running on real Android device
- [x] Publish to `awesome-mcp-servers`
- [x] Publish to `awesome-termux`
- [x] First official release with all ARM64 binaries (`v0.1.0`)
- [x] Contributing guide for new collaborators (`CONTRIBUTING.md`)

---

## PHASE 7 — mcp-clipboard [DONE]
> **Goal:** Clipboard management between Android and AI agents

### MCP Tools
| Tool                | Description                                  |
|---------------------|----------------------------------------------|
| `get_clipboard`     | Read current clipboard content               |
| `set_clipboard`     | Write text to clipboard                      |
| `clear_clipboard`   | Clear the clipboard and the history          |
| `clipboard_history` | In-process history of clipboard writes       |

### Tasks
- [x] Integrate `termux-clipboard-get` and `termux-clipboard-set`
- [x] Handle text input/output via standard streams
- [x] `clipboard_history` as an in-process, bounded history of writes (Termux:API has no history), sized by `DROIDMCP_CLIPBOARD_HISTORY_*`
- [x] Integration into build pipeline (Makefile/scripts)

---

## Future MCP Ideas

### PHASE 8 — mcp-notifications [DONE]
> **Goal:** Send and read Android notifications from AI agents

#### MCP Tools
| Tool                  | Description                                |
|-----------------------|--------------------------------------------|
| `send_notification`   | Push a notification to the Android device  |
| `list_notifications`  | List active notifications                  |
| `dismiss_notification`| Dismiss a specific notification            |
| `get_dnd_status`      | Check Do Not Disturb status                |

#### Tasks
- [x] Integrate `termux-notification` for sending notifications with title, content, id, and priority (returns {sent, id})
- [x] Implement `list_notifications` via `termux-notification-list` (JSON passthrough; needs Notification Access granted to Termux:API)
- [x] Implement `dismiss_notification` via `termux-notification-remove` by id
- [x] Implement `get_dnd_status` by reading `global zen_mode` from the Android settings provider (Termux:API has no DND getter), best-effort with a clear error when restricted
- [x] Integration into build pipeline (Makefile / `scripts/build-arm64.sh` / release workflow)
- [x] Documentation: server tables in both READMEs and a full `### mcp-notifications` section in `docs/usage.md` + `docs/usage.es.md`

---

### PHASE 9 — mcp-contacts [DONE]
> **Goal:** Read-only access to Android contacts for AI-assisted workflows

#### MCP Tools
| Tool                | Description                                  |
|---------------------|----------------------------------------------|
| `search_contacts`   | Search contacts by name or phone             |
| `get_contact`       | Get full details of a contact                |
| `list_groups`       | List contact groups                          |
| `export_contacts`   | Export contacts as vCard/JSON                |

#### Tasks
- [x] Integrate `termux-contact-list` for contact retrieval (backend takes no args; all filtering is in memory, so no injection surface)
- [x] Implement `search_contacts` with in-memory filtering by name and phone number (formatting-insensitive)
- [x] Implement `get_contact` returning structured JSON with all available fields (Termux:API `ContactList` exposes name + number)
- [x] Implement `list_groups` as a documented stub — Termux:API has no contact-groups endpoint
- [x] Implement `export_contacts` serializing results to vCard 3.0 (RFC 6350-escaped) or JSON
- [x] Integration into build pipeline (Makefile / `scripts/build-arm64.sh` / release workflow)
- [x] Documentation: server tables in both READMEs and a full `### mcp-contacts` section in `docs/usage.md` + `docs/usage.es.md`

---

### PHASE 10 — mcp-calendar [DONE]
> **Goal:** Calendar integration for scheduling and event management
> Termux:API has no calendar commands and Android's calendar provider is out
> of an app's reach without root, so the backend is CalDAV: the server works
> on the account the phone's calendar syncs with (DAVx⁵ or the provider's app),
> and changes reach the phone at its next sync.

#### MCP Tools
| Tool                | Description                                  |
|---------------------|----------------------------------------------|
| `list_calendars`    | List the account's calendars                 |
| `list_events`       | List upcoming events                         |
| `create_event`      | Create a new calendar event                  |
| `update_event`      | Modify an existing event                     |
| `delete_event`      | Remove a calendar event                      |
| `check_availability`| Check free/busy time slots                   |

#### Tasks
- [x] Backend: CalDAV (RFC 4791) through `emersion/go-webdav` and `go-ical`, configured with `DROIDMCP_CALDAV_URL` / `_USERNAME` / `_PASSWORD`; calendars discovered from the principal, or the URL used as the calendar home or a calendar itself. Works with Nextcloud, Radicale, Baïkal, iCloud and Fastmail; Google is out (its CalDAV needs OAuth)
- [x] Read events with a date range filter: a calendar-query per calendar, recurring events expanded on the device (`RRULE`, `RDATE`, comma-separated `EXDATE`, `RECURRENCE-ID` overrides) so the result does not depend on the server's expand support; IANA, prefixed and common Windows `TZID`s understood; text filter and result cap
- [x] Implement `create_event` with title, start/end time (or a duration, or an all-day date range), and optional description and location; written in UTC, never over an existing event (`If-None-Match: *`)
- [x] Implement `update_event` by event ID (the event's path, checked to lie inside one of the account's calendars), changing only the given fields, keeping the event's length and zone, bumping `SEQUENCE`, and conditional on the ETag read (`If-Match`) so a change made on the phone is not overwritten
- [x] Implement `delete_event` with confirmation of successful removal: conditional on the ETag, then read back until the server answers 404
- [x] Implement `check_availability` by scanning event slots for free/busy windows: merged busy blocks with their events, free slots of a minimum length, optional daily working hours on the wall clock; cancelled and transparent events (and all-day ones unless marked busy) do not block time
- [x] No dev mode; `https` required outside the local network, no credentials in the URL, no redirects to another host, 32 MiB response cap; time zone from `DROIDMCP_CALENDAR_TZ`, `TZ` or Android's own (shared with automation in `internal/localtz`)
- [x] Integration into build pipeline (Makefile / `scripts/build-arm64.sh` / release workflow), port `3014`
- [x] Documentation: server tables in both READMEs, a full `### mcp-calendar` section in `docs/usage.md` + `docs/usage.es.md`, and a threat-model section in `docs/security.md`

---

### PHASE 11 — mcp-media [DONE]
> **Goal:** Manage photos, videos, and audio files on the device

#### MCP Tools
| Tool                | Description                                  |
|---------------------|----------------------------------------------|
| `list_media`        | List media files (photos, videos, audio)     |
| `get_metadata`      | Read EXIF/metadata from a media file         |
| `convert_image`     | Convert image format or resize               |
| `extract_audio`     | Extract audio from video files               |
| `thumbnail`         | Generate thumbnail for a media file          |

#### Tasks
- [x] Implement `list_media` by scanning configurable directories for image, video, and audio extensions (recursion + kind filter + `max_results`)
- [x] Implement `get_metadata` in pure Go (stdlib image dimensions) enriched with `exiftool -json` tags when available
- [x] Implement `convert_image` and `thumbnail` via `ffmpeg` subprocess (scale filter, JPEG quality mapping, video frame seek)
- [x] Implement `extract_audio` from video using `ffmpeg -vn` (stream copy by default, optional re-encode)
- [x] Validate all input paths against `DROIDMCP_ROOT` to prevent path traversal (lexical + symlink-escape checks); server refuses to start without an API key
- [x] Integration into build pipeline (Makefile / `scripts/build-arm64.sh` / release workflow)
- [x] Documentation: server tables in both READMEs and a full `### mcp-media` section in `docs/usage.md` + `docs/usage.es.md`

---

### PHASE 12 — mcp-sms [DONE]
> **Goal:** SMS management via Termux:API for AI-powered messaging workflows

#### MCP Tools
| Tool                | Description                                  |
|---------------------|----------------------------------------------|
| `list_sms`          | List received/sent SMS messages              |
| `send_sms`          | Send an SMS message                          |
| `search_sms`        | Search messages by content or contact        |

#### Tasks
- [x] Integrate `termux-sms-list` with box type filter (all/inbox/sent/draft/outbox/failed/queued) and limit/offset paging
- [x] Implement `send_sms` via `termux-sms-send` with recipient validation (`^\+?[0-9]{3,}$`, comma-separated) and body on stdin (never argv)
- [x] Implement `search_sms` with in-memory filtering by body content and/or contact number (formatting-insensitive)
- [x] Handle Termux:API permission errors descriptively (non-zero exit surfaces stderr + exit code as JSON)
- [x] No dev mode — refuses to start without `DROIDMCP_SMS_KEY`/`DROIDMCP_API_KEY` (reads OTP/2FA, sends real SMS)
- [x] Integration into build pipeline (Makefile / `scripts/build-arm64.sh` / release workflow)
- [x] Documentation: server tables in both READMEs and a full `### mcp-sms` section in `docs/usage.md` + `docs/usage.es.md`

---

### PHASE 13 — mcp-sensors [DONE]
> **Goal:** Access Android hardware sensors for IoT and automation use cases

#### MCP Tools
| Tool                | Description                                  |
|---------------------|----------------------------------------------|
| `get_battery`       | Battery level, charging status, health       |
| `get_location`      | Current GPS coordinates                      |
| `get_wifi_info`     | Current WiFi network info                    |
| `get_brightness`    | Screen brightness level                      |
| `get_volume`        | Current volume levels                        |
| `list_sensors`      | List all available hardware sensors          |

#### Tasks
- [x] Implement `get_battery` via `termux-battery-status` returning level, status, and health
- [x] Implement `get_location` via `termux-location` with configurable provider (gps/network/passive) and request kind (once/last)
- [x] Implement `get_wifi_info` via `termux-wifi-connectioninfo` returning SSID, signal, and IP
- [x] Implement `get_brightness` and `get_volume` — volume via `termux-volume`; brightness read from the Android settings provider (`termux-brightness` is set-only), best-effort with a clear error when restricted
- [x] Implement `list_sensors` aggregating availability of each sensor tool plus the hardware inventory from `termux-sensor -l`
- [x] Integration into build pipeline (Makefile / `scripts/build-arm64.sh` / release workflow)
- [x] Documentation: server tables in both READMEs and a full `### mcp-sensors` section in `docs/usage.md` + `docs/usage.es.md`

---

### PHASE 14 — mcp-sqlite [DONE]
> **Goal:** Lightweight database operations for local data management

#### MCP Tools
| Tool                | Description                                  |
|---------------------|----------------------------------------------|
| `open_db`           | Open or create a SQLite database             |
| `query`             | Execute a SELECT query                       |
| `execute`           | Execute INSERT/UPDATE/DELETE statements       |
| `list_tables`       | List all tables in a database                |
| `describe_table`    | Get schema of a table                        |
| `export_csv`        | Export query results as CSV                  |

#### Tasks
- [x] Add `modernc.org/sqlite` as dependency (pure Go, no CGO required on ARM64)
- [x] Implement `open_db` with path validation against `DROIDMCP_ROOT` (creates the file + parent dirs; other tools require it to exist)
- [x] Implement `query` and `execute` using parameterized statements to prevent SQL injection (`query` is read-only-guarded; values bound via `args`)
- [x] Implement `list_tables` and `describe_table` via `sqlite_master` schema queries (table name validated before `PRAGMA table_info`)
- [x] Implement `export_csv` streaming query results row-by-row into CSV format
- [x] Integration into build pipeline (Makefile / `scripts/build-arm64.sh` / release workflow)
- [x] Documentation: server tables in both READMEs and a full `### mcp-sqlite` section in `docs/usage.md` + `docs/usage.es.md`

---

### PHASE 15 — mcp-llm-proxy [DONE]
> **Goal:** Proxy local LLMs running on device as MCP tools
> Ollama only: its REST API is what the tasks below target, and every tool maps
> 1:1 onto one endpoint. A llama.cpp backend would need a second client for no
> new capability, so it is out of scope.

#### MCP Tools
| Tool                | Description                                  |
|---------------------|----------------------------------------------|
| `list_models`       | List available local models                  |
| `generate`          | Generate text with a local model             |
| `embed`             | Generate embeddings from text                |
| `model_info`        | Get model metadata and capabilities          |

#### Tasks
- [x] Implement `list_models` by querying Ollama REST API (`GET /api/tags`), summarized to name/size/family/parameter size/quantization
- [x] Implement `generate` via Ollama `/api/generate` with streaming disabled; sampling options are only forwarded when set, so model defaults survive
- [x] Implement `embed` via Ollama `/api/embeddings` returning the float slice as JSON, with `include_vector: false` for callers that only need the dimensions
- [x] Implement `model_info` via Ollama `/api/show`, reading the context window from the architecture-namespaced key; raw modelfile/template/license behind `verbose`
- [x] Support configurable Ollama host via `DROIDMCP_OLLAMA_HOST` (default `http://127.0.0.1:11434` — the IPv4 literal, since `localhost` is IPv6-only under proot). Accepts `host`, `host:port` or a full URL; the host never comes from a tool argument
- [x] Off-device guard: a non-local daemon address is refused unless `DROIDMCP_LLMPROXY_ALLOW_REMOTE=1`, so prompts do not leave the network by accident. Enforced at three points — the configured address, the concrete IP at dial time (`net.Dialer.Control`, for hostnames that re-resolve), and a blanket refusal to follow redirects (Go replays the body on a 307)
- [x] Integration into build pipeline (Makefile / `scripts/build-arm64.sh` / release workflow)
- [x] Documentation: server tables in both READMEs, a full `### mcp-llm-proxy` section in `docs/usage.md` + `docs/usage.es.md`, and a row in `docs/security.md`

---

### PHASE 16 — mcp-automation [DONE]
> **Goal:** Task automation and cron-like scheduling on Android
> Scheduled in-process (the server is already long-lived, like every DroidMCP
> server), with scripts run by an embedded shell interpreter so a mandatory
> allowlist can check every command they start.

#### MCP Tools
| Tool                | Description                                  |
|---------------------|----------------------------------------------|
| `create_task`       | Schedule a recurring task                    |
| `list_tasks`        | List all scheduled tasks                     |
| `run_task`          | Manually trigger a scheduled task            |
| `delete_task`       | Remove a scheduled task                      |
| `task_history`      | View execution history of a task             |

#### Tasks
- [x] Design task persistence schema using a local JSON file (`DROIDMCP_AUTOMATION_DB`, default `~/.droidmcp/automation-tasks.json`, `0600`, written atomically); a corrupt file stops the server instead of being overwritten
- [x] Implement `create_task` accepting a 5-field cron expression (names, ranges, steps, lists, `@daily`-style macros; evaluated in `DROIDMCP_AUTOMATION_TZ`, `TZ` or Android's zone) or an interval (60 s – 366 days), with a shell script payload. Syntax errors, non-allowlisted commands, write redirections and schedules that never fire are rejected at creation
- [x] Run scripts in an embedded interpreter (`mvdan.cc/sh`) under a mandatory `DROIDMCP_AUTOMATION_ALLOWLIST`, checked on every command as it starts (pipes, `$(…)`, `eval`, background jobs); names resolve through the server's `PATH`; `LD_*`/`DYLD_*` changes and file-writing redirections refused; no dev mode
- [x] Implement `list_tasks` and `task_history` reading from the persistent store (newest 20 runs per task, last 4 KiB of output per stream)
- [x] Implement `run_task` for manual trigger with stdout/stderr output capture (256 KiB per stream, timeout up to 30 min)
- [x] Implement `delete_task` with cleanup of any associated scheduler entries, stopping a run in progress (SIGTERM to its process group); runs also stop on server shutdown
- [x] Integration into build pipeline (Makefile / `scripts/build-arm64.sh` / release workflow)
- [x] Documentation: server tables in both READMEs, a full `### mcp-automation` section in `docs/usage.md` + `docs/usage.es.md`, and a threat-model section in `docs/security.md`

---

*DroidMCP — Made from Android, for Android.*
