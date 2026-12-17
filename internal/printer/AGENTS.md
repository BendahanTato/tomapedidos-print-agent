# internal/printer

Score rationale: 13 files, 35 exports, the device abstraction every transport and the queue depend on; high reference centrality from `cmd/print-agent` and `server`.

## OVERVIEW
Defines the `Printer` interface and its transports (network TCP 9100, file debug, USB/GDI on Windows), plus the registry and heartbeat that keep status fresh.

## KEY SYMBOLS
- `printer.go` — `Printer` interface: `ID()`, `Open(ctx)`, `Write(ctx, payload)`, `Close()`, `Ping(ctx)`; `Status`; `NewFromConfig`; `Registry` (`Add`, `Printers`, `SetQueueDepth`); `Heartbeat`.
- `network.go` — raw TCP socket transport (typical port 9100).
- `file.go` — writes bytes to a path (debug/emulator).
- `usb_windows.go` / `gdi_windows.go` / `gdi_other.go` — Windows spooler/GDI printing.
- `usb_unix.go` — CUPS-backed Unix printing.
- `detect_type.go` — suggests transport from spooler metadata.
- `manager.go` — registry/heartbeat management.

## STATUS LIFECYCLE
- Statuses move through offline -> online via `Ping`/heartbeat; the registry stores the last error per printer.
- `SetQueueDepth` is updated by the queue so `/health` and `/printers` show backlog.
- `detect_type.go` maps spooler make/model to a suggested transport (network vs usb vs file).
- Network printers are dialed lazily on `Open`; a refused connect yields an offline stub, not a crash.

## CONVENTIONS
- Per-OS behavior lives in build-tagged files (`*_windows.go`, `*_unix.go`, `gdi_*.go`); keep the tags.
- A printer that fails to connect is still registered (shown offline) so operators see it exist; `NewFromConfig` returns a stub in that case.
- Heartbeat runs on a fixed interval (10s) and publishes status via the event bus.
- `NewFromConfig` is the single constructor used by `cmd/print-agent`; config drives type/host/port/code_page.

## ANTI-PATTERNS
- Do NOT drop failed printers from the registry; visibility-while-offline is intentional.
- Do NOT bypass the `Printer` interface when adding a transport — the queue and registry key off it.
- Do NOT assume CGO for spooler access; Windows uses GDI/print APIs in pure Go.
- Do NOT treat an offline printer as removable config; it must stay listed for the operator.
- Do NOT block `Write` on a dead connection beyond the configured timeout/retry path.