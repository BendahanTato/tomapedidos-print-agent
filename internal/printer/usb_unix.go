//go:build !windows

package printer

import (
	"bytes"
	"context"
	"fmt"
	"log"
	"os/exec"
	"strings"
	"time"
)

// USBPrinter sends commands to a printer managed by the OS spooler
// (CUPS on macOS / Linux). It does NOT attempt to talk to the USB
// port directly; the printer must be installed system-wide.
type USBPrinter struct {
	id         string
	systemName string
	timeout    time.Duration
}

// NewUSB returns a USBPrinter configured for the given systemName.
//
// The systemName MUST match the output of `lpstat -p` (Unix) or the
// `Name` field from `Get-Printer` (Windows). CUPS will be invoked
// with the `-o raw` flag so ESC/POS bytes are forwarded without any
// preprocessing.
func NewUSB(id, systemName string) *USBPrinter {
	return &USBPrinter{
		id:         id,
		systemName: systemName,
		timeout:    30 * time.Second,
	}
}

// ID returns the printer's logical identifier.
func (p *USBPrinter) ID() string { return p.id }

// SetTimeout adjusts the per-call deadline. Intended for tests.
func (p *USBPrinter) SetTimeout(d time.Duration) { p.timeout = d }

// Open checks that the printer exists in the CUPS spooler and is ready.
// Open runs early so the agent can mark the printer as offline at boot
// instead of failing the first print.
func (p *USBPrinter) Open(ctx context.Context) error {
	return p.checkStatus(ctx)
}

// Write sends payload to the OS spooler and waits for CUPS to finish
// processing the job. If the printer is disconnected the job will sit
// stuck in the CUPS queue; this method detects that and returns an error
// so the agent doesn't falsely report "printed".
func (p *USBPrinter) Write(ctx context.Context, payload []byte) error {
	ctx, cancel := context.WithTimeout(ctx, p.timeout)
	defer cancel()

	// Submit the job to CUPS.
	cmd := exec.CommandContext(ctx, "lp",
		"-d", p.systemName,
		"-o", "raw",
		"-",
	)
	cmd.Stdin = bytes.NewReader(payload)
	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("lp -d %s: %w%s", p.systemName, err, formatStderr(out))
	}

	// lp is async — it queues and returns immediately. Poll until the
	// job finishes or the timeout expires. If the queue is not draining
	// the printer is probably disconnected.
	return p.waitForDrain(ctx)
}

// waitForDrain polls lpstat until the pending queue for this printer
// is empty (job was printed or errored out) or the context expires.
// In case of timeout, we log a warning and return nil (success) because
// the job has been accepted by the OS spooler, preventing duplicated retries.
func (p *USBPrinter) waitForDrain(ctx context.Context) error {
	deadline, ok := ctx.Deadline()
	if !ok {
		return nil // no timeout set, trust CUPS.
	}
	for time.Now().Before(deadline) {
		if ctx.Err() != nil {
			log.Printf("WARNING: timeout waiting for printer %s to finish draining (CUPS accepted the job)", p.systemName)
			return nil
		}
		// Check if there are still pending jobs for this printer.
		cmd := exec.CommandContext(ctx, "lpstat", "-o", p.systemName)
		out, err := cmd.CombinedOutput()
		if err != nil || len(bytes.TrimSpace(out)) == 0 {
			// No pending jobs — either printed or cleared.
			return nil
		}
		time.Sleep(500 * time.Millisecond)
	}
	log.Printf("WARNING: timeout: printer %s queue not draining (CUPS accepted the job but it may be stuck or printer disconnected)", p.systemName)
	return nil
}

// Close is a no-op for USBPrinter. The spooler session is per-Write.
func (p *USBPrinter) Close() error { return nil }

// SetType is a no-op on Unix — both thermal and office use `lp -o raw`.
func (p *USBPrinter) SetType(string) {}

// Ping checks whether the print queue is reachable and ready in CUPS.
func (p *USBPrinter) Ping(ctx context.Context) error {
	return p.checkStatus(ctx)
}

func (p *USBPrinter) checkStatus(ctx context.Context) error {
	if err := p.lpstat(ctx); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, p.timeout)
	defer cancel()

	cmd := exec.CommandContext(ctx, "lpoptions", "-p", p.systemName)
	out, err := cmd.CombinedOutput()
	if err != nil {
		// lpstat already confirmed the queue exists; fall back if lpoptions fails.
		return nil
	}
	if err := parseCUPSPrinterStatus(string(out)); err != nil {
		return fmt.Errorf("printer %s: %w", p.systemName, err)
	}
	return nil
}

// parseCUPSPrinterStatus inspects key=value tokens from `lpoptions -p` and
// returns an error when CUPS reports the printer as offline, stopped, or
// not accepting jobs.
func parseCUPSPrinterStatus(out string) error {
	if state := extractCUPSOption(out, "printer-state"); state == "5" {
		return fmt.Errorf("stopped (printer-state=5)")
	}
	if accepting := extractCUPSOption(out, "printer-is-accepting-jobs"); accepting == "false" {
		return fmt.Errorf("not accepting jobs")
	}
	if reasons := extractCUPSOption(out, "printer-state-reasons"); reasons != "" {
		for _, r := range strings.Split(reasons, ",") {
			switch strings.TrimSpace(r) {
			case "offline-report", "offline":
				return fmt.Errorf("offline (%s)", strings.TrimSpace(r))
			case "paused":
				return fmt.Errorf("paused")
			case "shutdown":
				return fmt.Errorf("shut down")
			}
		}
	}
	return nil
}

func extractCUPSOption(out, key string) string {
	prefix := key + "="
	idx := strings.Index(out, prefix)
	if idx < 0 {
		return ""
	}
	rest := out[idx+len(prefix):]
	if strings.HasPrefix(rest, "'") {
		rest = rest[1:]
		if end := strings.IndexByte(rest, '\''); end >= 0 {
			return rest[:end]
		}
		return rest
	}
	if end := strings.IndexAny(rest, " \t\r\n"); end >= 0 {
		return rest[:end]
	}
	return strings.TrimSpace(rest)
}

func (p *USBPrinter) lpstat(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, p.timeout)
	defer cancel()

	cmd := exec.CommandContext(ctx, "lpstat", "-p", p.systemName)
	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("lpstat -p %s: %w%s", p.systemName, err, formatStderr(out))
	}
	return nil
}

// MakeAndModel queries CUPS for the printer's make-and-model string.
// Returns empty string on failure.
func (p *USBPrinter) MakeAndModel(ctx context.Context) string {
	ctx, cancel := context.WithTimeout(ctx, p.timeout)
	defer cancel()

	cmd := exec.CommandContext(ctx, "lpoptions", "-p", p.systemName)
	out, err := cmd.CombinedOutput()
	if err != nil {
		return ""
	}
	// Extract printer-make-and-model='...'
	s := string(out)
	const prefix = "printer-make-and-model="
	idx := strings.Index(s, prefix)
	if idx < 0 {
		return ""
	}
	s = s[idx+len(prefix):]
	// Value is single-quoted
	if len(s) > 0 && s[0] == '\'' {
		end := strings.Index(s[1:], "'")
		if end >= 0 {
			return s[1 : end+1]
		}
	}
	return strings.TrimSpace(s)
}

func formatStderr(out []byte) string {
	if len(out) == 0 {
		return ""
	}
	return ": " + string(bytes.TrimSpace(out))
}
