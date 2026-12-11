package telemetry

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/gorilla/websocket"
	"github.com/tomapedidos/print-agent/internal/config"
	"github.com/tomapedidos/print-agent/internal/version"
)

const (
	defaultRealtimeHeartbeat = 25 * time.Second
	realtimeMinBackoff       = 5 * time.Second
	realtimeMaxBackoff       = 60 * time.Second
	realtimeDisabledBackoff  = 5 * time.Minute
)

// RealtimeBootstrap is the JSON response returned by the primary connection
// endpoint (e.g. POST /api/print-agent/realtime).
type RealtimeBootstrap struct {
	Enabled     bool   `json:"enabled"`
	URL         string `json:"url"`
	APIKey      string `json:"api_key"`
	AccessToken string `json:"access_token,omitempty"`
	Channel     string `json:"channel"`
	PresenceKey string `json:"presence_key,omitempty"`
}

type realtimeBootstrapRequest struct {
	Hostname string        `json:"hostname"`
	Version  string        `json:"version"`
	Tenant   config.Tenant `json:"tenant"`
}

type phoenixMsg struct {
	Topic   string          `json:"topic"`
	Event   string          `json:"event"`
	Payload json.RawMessage `json:"payload"`
	Ref     string          `json:"ref,omitempty"`
}

// resolveRealtimeEndpoint returns the explicit realtime_endpoint_url if set,
// or derives /realtime from an endpoint_url ending in /heartbeat.
func resolveRealtimeEndpoint(t config.Telemetry) string {
	if ru := strings.TrimSpace(t.RealtimeEndpointURL); ru != "" {
		return ru
	}
	eu := strings.TrimSpace(t.EndpointURL)
	if eu == "" {
		return ""
	}
	u, err := url.Parse(eu)
	if err != nil {
		return ""
	}
	trimmed := strings.TrimRight(u.Path, "/")
	if !strings.HasSuffix(trimmed, "/heartbeat") {
		return ""
	}
	u.Path = strings.TrimSuffix(trimmed, "/heartbeat") + "/realtime"
	return u.String()
}

func buildRealtimeWSURL(rawURL, apiKey string) (string, error) {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return "", fmt.Errorf("invalid realtime url: %w", err)
	}
	switch strings.ToLower(u.Scheme) {
	case "https":
		u.Scheme = "wss"
	case "http":
		u.Scheme = "ws"
	case "wss", "ws":
	default:
		return "", fmt.Errorf("unsupported realtime url scheme %q", u.Scheme)
	}
	if u.Path == "" || u.Path == "/" {
		u.Path = "/realtime/v1/websocket"
	}
	q := u.Query()
	if apiKey != "" && q.Get("apikey") == "" {
		q.Set("apikey", apiKey)
	}
	if q.Get("vsn") == "" {
		q.Set("vsn", "1.0.0")
	}
	u.RawQuery = q.Encode()
	return u.String(), nil
}

func (r *Reporter) runRealtime(ctx context.Context) {
	backoff := realtimeMinBackoff
	for {
		if ctx.Err() != nil {
			return
		}
		if !r.isEnabled() {
			r.setRealtimeState(false, "", "")
			if !sleepCtx(ctx, 5*time.Second) {
				return
			}
			continue
		}

		cfg := r.deps.Config.Get()
		endpoint := resolveRealtimeEndpoint(cfg.Telemetry)
		if endpoint == "" {
			r.setRealtimeState(false, "", "")
			if !sleepCtx(ctx, 30*time.Second) {
				return
			}
			continue
		}

		boot, err := r.fetchRealtimeBootstrap(ctx, endpoint, cfg)
		if err != nil {
			r.setRealtimeState(false, "", err.Error())
			if r.deps.Log != nil {
				r.deps.Log.Debug("realtime bootstrap failed, using HTTP heartbeat fallback", slog.String("error", err.Error()))
			}
			if !sleepCtx(ctx, backoff) {
				return
			}
			backoff = nextBackoff(backoff)
			continue
		}
		if boot == nil {
			// Server does not enable Realtime for this agent (404 or enabled=false).
			r.setRealtimeState(false, "", "")
			if !sleepCtx(ctx, realtimeDisabledBackoff) {
				return
			}
			backoff = realtimeMinBackoff
			continue
		}

		connStart := time.Now()
		err = r.serveRealtimeSession(ctx, cfg, boot)
		r.setRealtimeState(false, "", errString(err))
		if ctx.Err() != nil {
			return
		}
		if err != nil && r.deps.Log != nil {
			r.deps.Log.Warn("realtime connection closed, falling back to HTTP heartbeat", slog.String("error", err.Error()))
		}
		// Reset backoff if the session stayed healthy for a while.
		if time.Since(connStart) > time.Minute {
			backoff = realtimeMinBackoff
		}
		if !sleepCtx(ctx, backoff) {
			return
		}
		backoff = nextBackoff(backoff)
	}
}

// normalizeBranchID maps the "branch_default" placeholder to an empty branch.
//
// The SaaS stores an agent's branch as NULL when the agent reports the
// "branch_default" placeholder (it means "no specific branch"), and it
// publishes/receives presence on the channel "print-agent:<tenant>:".
// This is used for the reported branch in the presence payload, which mirrors
// what the server persists.
//
// It must NOT be applied to the bootstrap request body: the agent token is
// HMAC-bound to the branch the agent was configured with, so the server
// verifies it against the raw branch id. The server normalizes it on its side.
func normalizeBranchID(branchID string) string {
	trimmed := strings.TrimSpace(branchID)
	if trimmed == "" || strings.EqualFold(trimmed, "branch_default") {
		return ""
	}
	return trimmed
}

func (r *Reporter) fetchRealtimeBootstrap(ctx context.Context, endpoint string, cfg config.Config) (*RealtimeBootstrap, error) {
	reqBody, err := json.Marshal(realtimeBootstrapRequest{
		Hostname: r.hostname,
		Version:  version.Version,
		Tenant:   cfg.Tenant,
	})
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(reqBody))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "tomapedidos-print-agent/"+version.Version)
	if tok := strings.TrimSpace(cfg.Telemetry.Token); tok != "" {
		req.Header.Set("Authorization", "Bearer "+tok)
	}

	resp, err := r.deps.HTTPClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusNotFound || resp.StatusCode == http.StatusNoContent {
		return nil, nil
	}
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 16*1024))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}

	var boot RealtimeBootstrap
	if err := json.Unmarshal(body, &boot); err != nil {
		return nil, fmt.Errorf("decode realtime bootstrap: %w", err)
	}
	if !boot.Enabled || strings.TrimSpace(boot.URL) == "" || strings.TrimSpace(boot.Channel) == "" {
		return nil, nil
	}
	return &boot, nil
}

func (r *Reporter) serveRealtimeSession(ctx context.Context, cfg config.Config, boot *RealtimeBootstrap) error {
	wsURL, err := buildRealtimeWSURL(boot.URL, boot.APIKey)
	if err != nil {
		return err
	}

	dialer := r.deps.WSDialer
	if dialer == nil {
		dialer = websocket.DefaultDialer
	}
	conn, _, err := dialer.DialContext(ctx, wsURL, nil)
	if err != nil {
		return fmt.Errorf("dial websocket: %w", err)
	}
	defer conn.Close()

	topic := strings.TrimSpace(boot.Channel)
	if !strings.HasPrefix(topic, "realtime:") {
		topic = "realtime:" + topic
	}
	presenceKey := strings.TrimSpace(boot.PresenceKey)
	if presenceKey == "" {
		presenceKey = r.hostname
	}

	var refSeq atomic.Uint64
	nextRef := func() string {
		return strconv.FormatUint(refSeq.Add(1), 10)
	}

	var writeMu sync.Mutex
	sendMsg := func(msg phoenixMsg) error {
		writeMu.Lock()
		defer writeMu.Unlock()
		_ = conn.SetWriteDeadline(time.Now().Add(10 * time.Second))
		return conn.WriteJSON(msg)
	}

	joinPayload := map[string]any{
		"config": map[string]any{
			"broadcast": map[string]any{"self": false},
			"presence":  map[string]any{"key": presenceKey},
			// The channel MUST be private: the SaaS publishes commands with
			// private=true and the RLS policies on realtime.messages only allow
			// private channels. Joining as a public channel silently drops every
			// broadcast and also lets a tenant join another tenant's channel.
			"private": true,
		},
	}
	if tok := strings.TrimSpace(boot.AccessToken); tok != "" {
		joinPayload["access_token"] = tok
	}
	joinRaw, _ := json.Marshal(joinPayload)
	joinRef := nextRef()
	if err := sendMsg(phoenixMsg{
		Topic:   topic,
		Event:   "phx_join",
		Payload: joinRaw,
		Ref:     joinRef,
	}); err != nil {
		return fmt.Errorf("send phx_join: %w", err)
	}

	hbInterval := r.deps.RealtimeHeartbeat
	if hbInterval <= 0 {
		hbInterval = defaultRealtimeHeartbeat
	}

	sessionCtx, cancelSession := context.WithCancel(ctx)
	defer cancelSession()

	errCh := make(chan error, 1)
	go func() {
		ticker := time.NewTicker(hbInterval)
		defer ticker.Stop()
		for {
			select {
			case <-sessionCtx.Done():
				return
			case <-ticker.C:
				if err := sendMsg(phoenixMsg{
					Topic:   "phoenix",
					Event:   "heartbeat",
					Payload: json.RawMessage(`{}`),
					Ref:     nextRef(),
				}); err != nil {
					select {
					case errCh <- fmt.Errorf("send phoenix heartbeat: %w", err):
					default:
					}
					return
				}
			}
		}
	}()

	// Close the websocket if ctx is cancelled so ReadMessage unblocks immediately.
	go func() {
		<-sessionCtx.Done()
		writeMu.Lock()
		_ = conn.WriteControl(websocket.CloseMessage, websocket.FormatCloseMessage(websocket.CloseNormalClosure, ""), time.Now().Add(time.Second))
		_ = conn.Close()
		writeMu.Unlock()
	}()

	for {
		select {
		case err := <-errCh:
			return err
		default:
		}

		_, data, err := conn.ReadMessage()
		if err != nil {
			if ctx.Err() != nil {
				return nil
			}
			return fmt.Errorf("read websocket: %w", err)
		}

		var msg phoenixMsg
		if err := json.Unmarshal(data, &msg); err != nil {
			continue
		}

		switch msg.Event {
		case "phx_reply":
			if msg.Topic == topic && msg.Ref == joinRef {
				var reply struct {
					Status   string          `json:"status"`
					Response json.RawMessage `json:"response"`
				}
				if json.Unmarshal(msg.Payload, &reply) == nil {
					if reply.Status != "ok" {
						return fmt.Errorf("phx_join rejected (%s): %s", reply.Status, strings.TrimSpace(string(reply.Response)))
					}
					r.setRealtimeState(true, topic, "")
					if r.deps.Log != nil {
						r.deps.Log.Info("realtime channel connected", slog.String("channel", topic))
					}
					// Track agent presence so Super Admin sees online/offline immediately.
					presPayload, _ := json.Marshal(map[string]any{
						"type":  "presence",
						"event": "track",
						"payload": map[string]any{
							"hostname":  r.hostname,
							"version":   version.Version,
							"tenant_id": cfg.Tenant.ID,
							"branch_id": normalizeBranchID(cfg.Tenant.BranchID),
							"online_at": time.Now().UTC().Format(time.RFC3339),
						},
					})
					_ = sendMsg(phoenixMsg{
						Topic:   topic,
						Event:   "presence",
						Payload: presPayload,
						Ref:     nextRef(),
					})
				}
			}
		case "broadcast":
			r.handleRealtimeBroadcast(ctx, msg.Payload)
		case "phx_error":
			if msg.Topic == topic {
				return fmt.Errorf("channel error on %s", topic)
			}
		case "phx_close":
			if msg.Topic == topic {
				return fmt.Errorf("channel closed on %s", topic)
			}
		}
	}
}

func (r *Reporter) handleRealtimeBroadcast(ctx context.Context, raw json.RawMessage) {
	var env struct {
		Event   string          `json:"event"`
		Payload json.RawMessage `json:"payload"`
	}
	if err := json.Unmarshal(raw, &env); err != nil {
		return
	}

	cmdName := strings.TrimSpace(strings.ToLower(env.Event))
	var data map[string]any
	if len(env.Payload) > 0 {
		_ = json.Unmarshal(env.Payload, &data)
	}
	if cmdName == "command" && data != nil {
		if c, ok := data["command"].(string); ok {
			cmdName = strings.TrimSpace(strings.ToLower(c))
		}
	}

	switch cmdName {
	case "refresh":
		go func() {
			_ = r.SendOnce(ctx)
		}()
	case "request_logs":
		go func() {
			_ = r.send(ctx, true)
		}()
	case "monitoring":
		if data == nil {
			return
		}
		var val *bool
		if b, ok := data["monitoring"].(bool); ok {
			val = &b
		} else if b, ok := data["enabled"].(bool); ok {
			val = &b
		}
		if val != nil {
			r.applyControl(HeartbeatResponse{Monitoring: val})
			if *val {
				go func() {
					_ = r.SendOnce(ctx)
				}()
			}
		}
	case "target_version":
		if data == nil || r.deps.Updater == nil {
			return
		}
		tv, _ := data["target_version"].(string)
		if tv == "" {
			tv, _ = data["version"].(string)
		}
		if tv != "" && r.deps.Config != nil && r.deps.Config.Get().AutoUpdate.Enabled {
			r.deps.Updater.TriggerTargetVersion(tv)
		}
	}
}

func sleepCtx(ctx context.Context, d time.Duration) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-t.C:
		return true
	}
}

func nextBackoff(cur time.Duration) time.Duration {
	next := cur * 2
	if next > realtimeMaxBackoff {
		return realtimeMaxBackoff
	}
	return next
}

func errString(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}
