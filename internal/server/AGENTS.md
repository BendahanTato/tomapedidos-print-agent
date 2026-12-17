# internal/server

Score rationale: largest package (18 files), owns the entire HTTP surface and the embedded web panel; high reference centrality from `cmd/print-agent`.

## OVERVIEW
chi-based HTTP API on loopback: auth, printers, print jobs, cash drawer, events, health, plus a PIN-gated web panel served at `/`.

## STRUCTURE
- `server.go` — `New(Deps)` route table + `DetectSystemPrinters` wiring.
- `handlers_print.go` — `POST /print`, `POST /print/batch`, declarative-template path.
- `handlers_printers.go` — `GET /printers`, `GET /printers/{id}`, `POST /pair`.
- `handlers_jobs.go` — `GET /jobs`, `GET /jobs/{id}`, reprint, delete.
- `handlers_cashdrawer.go` — `POST /cash-drawer/kick`.
- `handlers_health.go` — `GET /health` (version, uptime, printer status, telemetry, updater, log tail).
- `handlers_events.go` — `GET /events` WebSocket status stream.
- `detect_unix.go` / `detect_windows.go` / `detect_common.go` — OS spooler enumeration (build-tagged).
- `web/js/` — embedded panel assets.

## WHERE TO LOOK
| Task | Location |
|------|----------|
| Add endpoint | register in `server.go`, implement in the matching `handlers_*.go` |
| Auth / PIN | `POST /auth/login`, `POST /auth/logout`, panel pin from config |
| System printer detection | `detect_*.go` (keep build tags) |
| Hot reload | `PUT /config` re-attaches to the agent root context |

## CONVENTIONS
- One `handlers_<domain>.go` file per domain; keep route registration centralized in `server.go`.
- Print handlers accept both legacy payload and declarative envelope; declarative failures fall back to legacy rendering.
- CORS is permissive for the loopback panel; Private-Network-Access preflight headers are set for Chrome/Edge.

## ANTI-PATTERNS
- Do NOT expose this mux to a non-loopback listener (enforced by config/bind, not here).
- Do NOT poll for status in the panel; use `/events`.
- Do NOT decode request bodies leniently when they carry the print contract — see `internal/printtemplate`.