// Package telemetry pushes periodic outbound HTTPS heartbeats to TomaPedidos
// so operators can monitor remote agents, printer statuses, and failed jobs
// without inbound ports, VPNs, or agents.
//
// If the server responds with {"target_version": "vX.Y.Z"}, the reporter
// notifies the updater to perform a remote upgrade or rollback.
package telemetry

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/gorilla/websocket"
	"github.com/tomapedidos/print-agent/internal/config"
	"github.com/tomapedidos/print-agent/internal/logging"
	"github.com/tomapedidos/print-agent/internal/printer"
	"github.com/tomapedidos/print-agent/internal/queue"
	"github.com/tomapedidos/print-agent/internal/updater"
	"github.com/tomapedidos/print-agent/internal/version"
)

// Status summarizes the state of outbound remote monitoring for /health, doctor, and the UI.
type Status struct {
	Enabled           bool      `json:"enabled"`
	EndpointURL       string    `json:"endpoint_url,omitempty"`
	LastSentAt        time.Time `json:"last_sent_at,omitempty"`
	LastStatusCode    int       `json:"last_status_code,omitempty"`
	LastError         string    `json:"last_error,omitempty"`
	RealtimeConnected bool      `json:"realtime_connected,omitempty"`
	RealtimeChannel   string    `json:"realtime_channel,omitempty"`
	RealtimeError     string    `json:"realtime_error,omitempty"`
}

// HeartbeatPayload is the JSON body POSTed to Telemetry.EndpointURL.
type HeartbeatPayload struct {
	Hostname            string           `json:"hostname"`
	OS                  string           `json:"os"`
	Arch                string           `json:"arch"`
	Version             string           `json:"version"`
	Commit              string           `json:"commit"`
	BuildTime           string           `json:"build_time"`
	UptimeSec           int64            `json:"uptime_sec"`
	SentAt              time.Time        `json:"sent_at"`
	Tenant              config.Tenant    `json:"tenant"`
	System              SystemInfo       `json:"system"`
	Printers            []PrinterState   `json:"printers"`
	DetectedPrinters    []SpoolerPrinter `json:"detected_printers,omitempty"`
	Jobs                JobsSummary      `json:"jobs"`
	RecentFailedJobs    []FailedJobBrief `json:"recent_failed_jobs,omitempty"`
	RecentErrorLogs     []string         `json:"recent_error_logs,omitempty"`
	LogTail             string           `json:"log_tail,omitempty"`
	ExtendedDiagnostics string           `json:"extended_diagnostics,omitempty"`
	Updater             updater.Status   `json:"updater"`
	// Idle marks a tiny keep-alive ping sent while the server has paused monitoring.
	Idle bool `json:"idle,omitempty"`
}

// SpoolerPrinter represents an OS-level printer visible in Windows Spooler / CUPS.
type SpoolerPrinter struct {
	Name          string `json:"name"`
	MakeAndModel  string `json:"make_and_model,omitempty"`
	SuggestedType string `json:"suggested_type,omitempty"`
}

// PrinterState describes a single registered printer in the heartbeat.
type PrinterState struct {
	ID          string     `json:"id"`
	Name        string     `json:"name"`
	Type        string     `json:"type"`
	Status      string     `json:"status"`
	QueueDepth  int        `json:"queue_depth"`
	LastPrintAt *time.Time `json:"last_print_at,omitempty"`
	LastError   string     `json:"last_error,omitempty"`
}

// JobsSummary aggregates recent job counts by state.
type JobsSummary struct {
	Queued   int `json:"queued"`
	Printing int `json:"printing"`
	Failed   int `json:"failed"`
}

// FailedJobBrief surfaces recent print failures so support immediately sees root causes.
type FailedJobBrief struct {
	ID         string    `json:"id"`
	PrinterID  string    `json:"printer_id"`
	LastError  string    `json:"last_error"`
	FinishedAt time.Time `json:"finished_at,omitempty"`
}

// HeartbeatResponse is the optional JSON response returned by the cloud endpoint.
type HeartbeatResponse struct {
	OK            bool   `json:"ok"`
	TargetVersion string `json:"target_version,omitempty"`
	RequestLogs   bool   `json:"request_logs,omitempty"`
	// Monitoring=false means the super-admin paused full heartbeats: only send idle pings.
	Monitoring *bool `json:"monitoring,omitempty"`
	// Refresh=true asks for an immediate full heartbeat.
	Refresh         bool `json:"refresh,omitempty"`
	IdleIntervalSec int  `json:"idle_interval_sec,omitempty"`
}

const defaultIdleInterval = 120 * time.Second

// Deps holds the runtime dependencies read by the Reporter.
type Deps struct {
	Config            *config.Store
	Registry          *printer.Registry
	Queue             *queue.Queue
	Updater           *updater.Updater
	LogRing           *logging.RingBuffer
	LogFilePath       func() string
	DetectPrinters    func(ctx context.Context) []SpoolerPrinter
	StartedAt         time.Time
	Log               *slog.Logger
	HTTPClient        *http.Client
	WSDialer          *websocket.Dialer
	RealtimeHeartbeat time.Duration
}

// Reporter periodically pushes HeartbeatPayload over HTTPS.
type Reporter struct {
	deps     Deps
	hostname string

	mu                sync.Mutex
	status            Status
	paused            bool
	idleInterval      time.Duration
	realtimeConnected bool
	realtimeChannel   string
	realtimeError     string
}

// New creates a Reporter.
func New(d Deps) *Reporter {
	if d.HTTPClient == nil {
		d.HTTPClient = &http.Client{Timeout: 10 * time.Second}
	}
	if d.StartedAt.IsZero() {
		d.StartedAt = time.Now()
	}
	host, _ := os.Hostname()
	return &Reporter{
		deps:     d,
		hostname: host,
	}
}

// GetStatus returns a thread-safe snapshot of the last heartbeat result.
func (r *Reporter) GetStatus() Status {
	r.mu.Lock()
	defer r.mu.Unlock()
	st := r.status
	st.RealtimeConnected = r.realtimeConnected
	st.RealtimeChannel = r.realtimeChannel
	st.RealtimeError = r.realtimeError
	if r.deps.Config != nil {
		tcfg := r.deps.Config.Get().Telemetry
		st.Enabled = tcfg.Enabled
		st.EndpointURL = tcfg.EndpointURL
	}
	return st
}

func (r *Reporter) setRealtimeState(connected bool, channel, errMsg string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.realtimeConnected = connected
	r.realtimeChannel = channel
	r.realtimeError = errMsg
}

func (r *Reporter) isRealtimeConnected() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.realtimeConnected
}

// Run loops until ctx is cancelled, pushing heartbeats whenever telemetry is enabled.
// When a Supabase Realtime channel is connected, periodic HTTP polling is suspended
// and heartbeats are sent on demand (e.g. via Realtime "refresh" / "request_logs").
func (r *Reporter) Run(ctx context.Context) {
	go r.runRealtime(ctx)

	// Initial push shortly after boot so newly started agents appear online quickly.
	initTimer := time.NewTimer(3 * time.Second)
	defer initTimer.Stop()

	ticker := time.NewTicker(5 * time.Second)
	defer ticker.Stop()

	var lastSent time.Time
	for {
		select {
		case <-ctx.Done():
			return
		case <-initTimer.C:
			if r.isEnabled() {
				r.tick(ctx)
				lastSent = time.Now()
			}
		case <-ticker.C:
			if !r.isEnabled() || r.isRealtimeConnected() {
				continue
			}
			interval := r.interval()
			if time.Since(lastSent) < interval {
				continue
			}
			r.tick(ctx)
			lastSent = time.Now()
		}
	}
}

// tick sends a full heartbeat, or only a tiny idle ping while the server has
// paused monitoring for this agent.
func (r *Reporter) tick(ctx context.Context) {
	if r.isPaused() {
		_ = r.doSend(ctx, false, true)
		return
	}
	_ = r.SendOnce(ctx)
}

func (r *Reporter) isPaused() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.paused
}

// SendOnce builds and sends a single heartbeat immediately. Returns an error
// if telemetry is not configured or the remote server rejects the request.
func (r *Reporter) SendOnce(ctx context.Context) error {
	return r.send(ctx, false)
}

func (r *Reporter) send(ctx context.Context, includeExtended bool) error {
	return r.doSend(ctx, includeExtended, false)
}

func (r *Reporter) doSend(ctx context.Context, includeExtended, idle bool) error {
	if r.deps.Config == nil {
		return fmt.Errorf("config store unavailable")
	}
	cfg := r.deps.Config.Get()
	endpoint := strings.TrimSpace(cfg.Telemetry.EndpointURL)
	if endpoint == "" {
		return fmt.Errorf("telemetry.endpoint_url is empty")
	}

	var payload HeartbeatPayload
	if idle {
		payload = HeartbeatPayload{
			Hostname: r.hostname,
			Version:  version.Version,
			SentAt:   time.Now().UTC(),
			Tenant:   cfg.Tenant,
			Idle:     true,
		}
	} else {
		payload = r.buildPayload(cfg, includeExtended)
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return err
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		r.recordResult(0, err)
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "tomapedidos-print-agent/"+version.Version)
	if tok := strings.TrimSpace(cfg.Telemetry.Token); tok != "" {
		req.Header.Set("Authorization", "Bearer "+tok)
	}

	resp, err := r.deps.HTTPClient.Do(req)
	if err != nil {
		r.recordResult(0, err)
		if r.deps.Log != nil {
			r.deps.Log.Warn("telemetry heartbeat failed", slog.String("error", err.Error()))
		}
		return err
	}
	defer resp.Body.Close()

	respBytes, _ := io.ReadAll(io.LimitReader(resp.Body, 16*1024))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		err := fmt.Errorf("HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(respBytes)))
		r.recordResult(resp.StatusCode, err)
		if r.deps.Log != nil {
			r.deps.Log.Warn("telemetry heartbeat rejected", slog.Int("status", resp.StatusCode))
		}
		return err
	}

	r.recordResult(resp.StatusCode, nil)

	var hbResp HeartbeatResponse
	if len(respBytes) > 0 && json.Unmarshal(respBytes, &hbResp) == nil {
		if hbResp.TargetVersion != "" && cfg.AutoUpdate.Enabled && r.deps.Updater != nil {
			r.deps.Updater.TriggerTargetVersion(hbResp.TargetVersion)
		}
		r.applyControl(hbResp)
		if hbResp.RequestLogs && !includeExtended {
			// Upload full extended diagnostics once in a follow-up request.
			_ = r.send(ctx, true)
		} else if hbResp.Refresh && idle {
			// Super-admin asked for fresh data: send the full heartbeat now.
			_ = r.send(ctx, false)
		}
	}
	return nil
}

// applyControl records the pause/idle-interval hints returned by the server.
// Old servers omit them, which keeps the previous always-on behaviour.
func (r *Reporter) applyControl(resp HeartbeatResponse) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if resp.Monitoring != nil {
		r.paused = !*resp.Monitoring
	}
	if resp.IdleIntervalSec > 0 {
		r.idleInterval = time.Duration(resp.IdleIntervalSec) * time.Second
	}
}

func (r *Reporter) buildPayload(cfg config.Config, includeExtended bool) HeartbeatPayload {
	var printers []PrinterState
	if r.deps.Registry != nil {
		all := r.deps.Registry.All()
		printers = make([]PrinterState, 0, len(all))
		for _, p := range all {
			ps := PrinterState{
				ID:         p.ID,
				Name:       p.Name,
				Type:       p.Type,
				Status:     string(p.Status),
				QueueDepth: p.QueueDepth,
				LastError:  p.LastError,
			}
			if !p.LastPrintAt.IsZero() {
				t := p.LastPrintAt.UTC()
				ps.LastPrintAt = &t
			}
			printers = append(printers, ps)
		}
	}

	var jobsSummary JobsSummary
	var recentFailed []FailedJobBrief
	if r.deps.Queue != nil {
		recent := r.deps.Queue.List(100, "")
		for _, j := range recent {
			switch j.Status {
			case queue.StatusQueued:
				jobsSummary.Queued++
			case queue.StatusPrinting:
				jobsSummary.Printing++
			case queue.StatusFailed:
				jobsSummary.Failed++
				if len(recentFailed) < 5 {
					recentFailed = append(recentFailed, FailedJobBrief{
						ID:         j.ID,
						PrinterID:  j.PrinterID,
						LastError:  j.LastError,
						FinishedAt: j.FinishedAt.UTC(),
					})
				}
			}
		}
	}

	var upStatus updater.Status
	if r.deps.Updater != nil {
		upStatus = r.deps.Updater.GetStatus()
	}

	var detected []SpoolerPrinter
	if r.deps.DetectPrinters != nil {
		detCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		detected = r.deps.DetectPrinters(detCtx)
		cancel()
	}

	var recentErrors []string
	var logTail string
	if r.deps.LogRing != nil {
		recentErrors = r.deps.LogRing.ErrorLines(30)
		logTail = r.deps.LogRing.Tail(60)
	}
	if logTail == "" && r.deps.LogFilePath != nil {
		logTail = readFileTailLines(r.deps.LogFilePath(), 60, 24*1024)
	}

	var extended string
	if includeExtended {
		extended = r.buildExtendedDiagnostics(cfg)
	}

	return HeartbeatPayload{
		Hostname:            r.hostname,
		OS:                  runtime.GOOS,
		Arch:                runtime.GOARCH,
		Version:             version.Version,
		Commit:              version.Commit,
		BuildTime:           version.BuildTime,
		UptimeSec:           int64(time.Since(r.deps.StartedAt).Seconds()),
		SentAt:              time.Now().UTC(),
		Tenant:              cfg.Tenant,
		System:              collectSystemInfo(),
		Printers:            printers,
		DetectedPrinters:    detected,
		Jobs:                jobsSummary,
		RecentFailedJobs:    recentFailed,
		RecentErrorLogs:     recentErrors,
		LogTail:             logTail,
		ExtendedDiagnostics: extended,
		Updater:             upStatus,
	}
}

func (r *Reporter) buildExtendedDiagnostics(cfg config.Config) string {
	var sb strings.Builder
	sb.WriteString("=== SANITIZED CONFIG ===\n")
	sanitized := cfg
	if sanitized.Panel.PIN != "" {
		sanitized.Panel.PIN = "****"
	}
	if sanitized.Telemetry.Token != "" {
		sanitized.Telemetry.Token = "****"
	}
	if cfgBytes, err := json.MarshalIndent(sanitized, "", "  "); err == nil {
		sb.Write(cfgBytes)
		sb.WriteString("\n\n")
	}

	sb.WriteString("=== AGENT LOG (LAST 500 LINES) ===\n")
	var fileLogs string
	if r.deps.LogFilePath != nil {
		fileLogs = readFileTailLines(r.deps.LogFilePath(), 500, 128*1024)
	}
	if fileLogs != "" {
		sb.WriteString(fileLogs)
	} else if r.deps.LogRing != nil {
		sb.WriteString(r.deps.LogRing.Tail(120))
	} else {
		sb.WriteString("(no log lines available)")
	}
	sb.WriteByte('\n')
	return sb.String()
}

func readFileTailLines(path string, maxLines int, maxBytes int64) string {
	if path == "" {
		return ""
	}
	f, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer f.Close()

	stat, err := f.Stat()
	if err != nil || stat.Size() == 0 {
		return ""
	}
	offset := int64(0)
	if stat.Size() > maxBytes {
		offset = stat.Size() - maxBytes
	}
	if offset > 0 {
		_, _ = f.Seek(offset, io.SeekStart)
	}
	raw, err := io.ReadAll(io.LimitReader(f, maxBytes))
	if err != nil || len(raw) == 0 {
		return ""
	}
	text := strings.ReplaceAll(string(raw), "\r\n", "\n")
	if offset > 0 {
		if nl := strings.IndexByte(text, '\n'); nl >= 0 {
			text = text[nl+1:]
		}
	}
	lines := strings.Split(strings.TrimRight(text, "\n"), "\n")
	if len(lines) > maxLines {
		lines = lines[len(lines)-maxLines:]
	}
	return strings.Join(lines, "\n")
}

func (r *Reporter) isEnabled() bool {
	if r.deps.Config == nil {
		return false
	}
	t := r.deps.Config.Get().Telemetry
	return t.Enabled && strings.TrimSpace(t.EndpointURL) != ""
}

func (r *Reporter) interval() time.Duration {
	r.mu.Lock()
	paused, idle := r.paused, r.idleInterval
	r.mu.Unlock()
	if paused {
		if idle <= 0 {
			idle = defaultIdleInterval
		}
		return idle
	}
	sec := 60
	if r.deps.Config != nil && r.deps.Config.Get().Telemetry.IntervalSec > 0 {
		sec = r.deps.Config.Get().Telemetry.IntervalSec
	}
	if sec < 10 {
		sec = 10
	}
	return time.Duration(sec) * time.Second
}

func (r *Reporter) recordResult(code int, err error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.status.LastSentAt = time.Now().UTC()
	r.status.LastStatusCode = code
	if err != nil {
		r.status.LastError = err.Error()
	} else {
		r.status.LastError = ""
	}
}
