# PROJECT KNOWLEDGE BASE

**Generated:** 2026-12-17
**Commit:** e2758ed
**Branch:** feat/print-text-fonts

## OVERVIEW
Local print agent for tomaPedidos: a single Go binary bound to `127.0.0.1:4510` that the cashier browser calls to print thermal tickets silently (no `window.print`, no cloud relay). Talks ESC/POS over TCP 9100, OS spooler, or a debug file.

## STRUCTURE
```
print-agent/
├── cmd/print-agent/       # main.go: subcommand CLI + wiring (start/doctor/render-layout/update/service)
├── internal/
│   ├── server/            # chi HTTP API + handlers + embedded web panel (see its AGENTS.md)
│   ├── printtemplate/     # declarative template contract v1 -> canonical layout (see its AGENTS.md)
│   ├── printer/           # Printer interface + network/file/usb/gdi impls + registry (see its AGENTS.md)
│   ├── escpos/            # byte-level ESC/POS builder + legacy templates (see its AGENTS.md)
│   ├── queue/             # FIFO-per-printer queue, retries, SQLite persistence (modernc.org/sqlite)
│   ├── telemetry/         # Supabase Realtime/heartbeat reporter (reporter.go ~546 LOC)
│   ├── updater/           # self-update: download release asset, verify SHA256, replace binary
│   ├── config/            # JSON config load/hot-reload, tenant + printers + queue + panel pin
│   ├── service/           # OS service install/run (launchd / systemd / SCM)
│   ├── logging/           # slog JSON, rotating file writer, ring buffer for /health tail
│   ├── eventbus/          # in-process pub/sub for status events
│   └── version/           # Version/Commit/BuildTime, injected via -ldflags at build
├── templates/             # legacy .tmpl ticket layouts (caja/cocina/default/pizzeria)
├── configs/printers.example.json
├── install/               # install.sh / install.ps1 / windows installer assets
└── scripts/build.sh       # cross-compile 6 targets + SHA256SUMS
```

## WHERE TO LOOK
| Task | Location | Notes |
|------|----------|-------|
| Add/change an HTTP endpoint | `internal/server/handlers_*.go` + `server.go` route table | handlers split by domain |
| Change print-template contract | `internal/printtemplate/contract.go`, `layout.go` | MUST mirror web schema + conformance |
| Add a printer transport | `internal/printer/` | per-OS files with build tags |
| Change ESC/POS output | `internal/escpos/escpos.go` (Builder), `templates.go` (legacy) | see anti-patterns |
| Job queue / retry behavior | `internal/queue/` | SQLite-backed, dedup window |
| Build / release | `scripts/build.sh`, `.github/workflows/release.yml` | tag `v*` triggers release |

## CODE MAP
Centrality not measured by LSP (gopls just installed; no reference index yet). Key anchors:
| Symbol | Type | Location | Role |
|--------|------|----------|------|
| `Printer` | interface | `internal/printer/printer.go` | ID/Open/Write/Close/Ping — every transport implements it |
| `server.New(Deps)` | func | `internal/server/server.go` | builds chi mux from deps |
| `printtemplate.RenderEnvelopeToLayout` | func | `internal/printtemplate/layout.go` | contract v1 -> canonical layout |
| `queue.NewPool` / `queue.New` | func | `internal/queue/` | worker pool + persistent queue |
| `config.Load` | func | `internal/config/config.go` | load + hot-reload store |
| `escpos.Builder` | type | `internal/escpos/escpos.go` | fluent ESC/POS byte writer |

## CONVENTIONS
- Loopback-only: binds `127.0.0.1` by default; never expose to LAN.
- CGO disabled (`CGO_ENABLED=0`); pure-Go SQLite via `modernc.org/sqlite`.
- Version metadata injected via `-ldflags -X .../version.Version/Commit/BuildTime`.
- JSON decoding of the print contract is STRICT (`DisallowUnknownFields`) — see printtemplate.
- Docs/comments mix Spanish (README, MANUAL, some comments) and English (code identifiers, most comments).
- Per-OS behavior via build-tagged files (`*_windows.go`, `*_unix.go`, `detect_*.go`).

## ANTI-PATTERNS (THIS PROJECT)
- NEVER fall back to raw UTF-8 in `internal/escpos` — it corrupts ESC/POS output (stated in code).
- NEVER bind to a non-loopback address.
- Do NOT enable CGO or add cgo-backed deps.
- Do NOT add fields to the print-template contract without updating the web schema AND keeping TS/Go conformance byte-identical.
- Do NOT reset ESC/POS state mid-ticket; reset style/align/size after each styled run.

## UNIQUE STYLES
- Subcommand CLI (`start`, `doctor`, `render-layout`, `update`, `install`, ...), not flag-only.
- Roadmap tracked as milestones M1–M9 in README; several still "pendiente".
- Windows build keeps symbols (no `-s -w`) + `goversioninfo` resources to dodge antivirus false positives.
- Windows service runs from System32, so relative `./data/jobs.db` is redirected to `%ProgramData%\Tomapedidos`.

## COMMANDS
```bash
go build -o print-agent ./cmd/print-agent   # build current OS
go test ./...                               # tests
./scripts/build.sh                          # cross-compile 6 targets + SHA256SUMS
./print-agent start --config ./configs/printers.json
./print-agent doctor                        # env + health + spooler diagnostics
./print-agent render-layout --input env.json --columns 42
```

## NOTES
- Release is tag-driven: push `v*` -> `.github/workflows/release.yml` builds 6 binaries + installers.
- `data/jobs.db` is a runtime SQLite artifact; do not commit changes to it.
- Conformance harness lives in the WEB repo (`scripts/qa/print-template-conformance.mjs`) and drives the agent's `render-layout`.
- `gopls` is the Go LSP (installed at `~/go/bin/gopls`).