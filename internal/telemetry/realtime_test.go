package telemetry

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"github.com/tomapedidos/print-agent/internal/config"
	"github.com/tomapedidos/print-agent/internal/updater"
)

func TestResolveRealtimeEndpoint(t *testing.T) {
	cases := []struct {
		name string
		tel  config.Telemetry
		want string
	}{
		{
			name: "explicit realtime_endpoint_url",
			tel: config.Telemetry{
				EndpointURL:         "https://www.tomapedidos.online/api/print-agent/heartbeat",
				RealtimeEndpointURL: "https://custom.example.com/rt",
			},
			want: "https://custom.example.com/rt",
		},
		{
			name: "derived from /heartbeat",
			tel: config.Telemetry{
				EndpointURL: "https://www.tomapedidos.online/api/print-agent/heartbeat",
			},
			want: "https://www.tomapedidos.online/api/print-agent/realtime",
		},
		{
			name: "non-heartbeat endpoint returns empty",
			tel: config.Telemetry{
				EndpointURL: "http://127.0.0.1:8080/custom",
			},
			want: "",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := resolveRealtimeEndpoint(tc.tel); got != tc.want {
				t.Errorf("resolveRealtimeEndpoint() = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestBuildRealtimeWSURL(t *testing.T) {
	got, err := buildRealtimeWSURL("https://proj.supabase.co", "anon_123")
	if err != nil {
		t.Fatalf("buildRealtimeWSURL: %v", err)
	}
	if !strings.HasPrefix(got, "wss://proj.supabase.co/realtime/v1/websocket?") {
		t.Fatalf("unexpected url: %s", got)
	}
	if !strings.Contains(got, "apikey=anon_123") || !strings.Contains(got, "vsn=1.0.0") {
		t.Fatalf("missing query params in %s", got)
	}
}

func TestRealtimeSessionReceivesCommandsAndTracksPresence(t *testing.T) {
	var heartbeats atomic.Int32
	var phoenixHBs atomic.Int32
	var presenceTracked atomic.Bool
	var apiKeySeen string

	var wsServerURL string
	upgrader := websocket.Upgrader{CheckOrigin: func(*http.Request) bool { return true }}

	var mu sync.Mutex
	var wsConn *websocket.Conn

	wsReady := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/print-agent/realtime":
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(RealtimeBootstrap{
				Enabled:     true,
				URL:         wsServerURL,
				APIKey:      "anon_key_test",
				AccessToken: "jwt_tenant_1",
				Channel:     "print-agent:tenant_1:branch_1",
				PresenceKey: "caja-1",
			})
		case "/api/print-agent/heartbeat":
			heartbeats.Add(1)
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"ok":true}`))
		case "/realtime/v1/websocket":
			apiKeySeen = r.URL.Query().Get("apikey")
			c, err := upgrader.Upgrade(w, r, nil)
			if err != nil {
				t.Errorf("upgrade: %v", err)
				return
			}
			mu.Lock()
			wsConn = c
			mu.Unlock()
			defer c.Close()

			for {
				_, raw, err := c.ReadMessage()
				if err != nil {
					return
				}
				var msg phoenixMsg
				if json.Unmarshal(raw, &msg) != nil {
					continue
				}
				switch msg.Event {
				case "phx_join":
					_ = c.WriteJSON(map[string]any{
						"topic":   msg.Topic,
						"event":   "phx_reply",
						"ref":     msg.Ref,
						"payload": map[string]any{"status": "ok", "response": map[string]any{}},
					})
				case "presence":
					presenceTracked.Store(true)
					select {
					case <-wsReady:
					default:
						close(wsReady)
					}
				case "heartbeat":
					phoenixHBs.Add(1)
				}
			}
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	wsServerURL = "ws" + strings.TrimPrefix(srv.URL, "http") + "/realtime/v1/websocket"

	cfgPath := filepath.Join(t.TempDir(), "printers.json")
	store, err := config.Load(cfgPath, true)
	if err != nil {
		t.Fatalf("config.Load: %v", err)
	}
	cfg := store.Get()
	cfg.Tenant = config.Tenant{ID: "tenant_1", BranchID: "branch_1"}
	cfg.Telemetry = config.Telemetry{
		Enabled:     true,
		EndpointURL: srv.URL + "/api/print-agent/heartbeat",
		Token:       "tok_1",
		IntervalSec: 10,
	}
	cfg.AutoUpdate.Enabled = true
	if err := store.Replace(cfg); err != nil {
		t.Fatalf("store.Replace: %v", err)
	}

	up := updater.New(updater.Options{
		CurrentVersion: "v0.4.0",
		ConfigFn:       func() config.AutoUpdate { return store.Get().AutoUpdate },
	})

	rep := New(Deps{
		Config:            store,
		Updater:           up,
		RealtimeHeartbeat: 30 * time.Millisecond,
	})

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go rep.Run(ctx)

	select {
	case <-wsReady:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for realtime phx_join + presence")
	}

	if apiKeySeen != "anon_key_test" {
		t.Errorf("apikey = %q, want anon_key_test", apiKeySeen)
	}
	if !presenceTracked.Load() {
		t.Errorf("expected presence track message")
	}
	st := rep.GetStatus()
	if !st.RealtimeConnected || st.RealtimeChannel != "realtime:print-agent:tenant_1:branch_1" {
		t.Errorf("unexpected realtime status: %+v", st)
	}

	// Wait for at least 1 phoenix heartbeat.
	deadline := time.Now().Add(2 * time.Second)
	for phoenixHBs.Load() == 0 && time.Now().Before(deadline) {
		time.Sleep(15 * time.Millisecond)
	}
	if phoenixHBs.Load() == 0 {
		t.Errorf("expected at least 1 phoenix heartbeat")
	}

	// Send broadcast commands from "Super Admin".
	mu.Lock()
	c := wsConn
	mu.Unlock()

	sendBroadcast := func(event string, payload any) {
		mu.Lock()
		defer mu.Unlock()
		_ = c.WriteJSON(map[string]any{
			"topic": "realtime:print-agent:tenant_1:branch_1",
			"event": "broadcast",
			"payload": map[string]any{
				"type":    "broadcast",
				"event":   event,
				"payload": payload,
			},
		})
	}

	beforeHB := heartbeats.Load()
	sendBroadcast("refresh", map[string]any{})
	deadline = time.Now().Add(2 * time.Second)
	for heartbeats.Load() <= beforeHB && time.Now().Before(deadline) {
		time.Sleep(15 * time.Millisecond)
	}
	if heartbeats.Load() <= beforeHB {
		t.Errorf("expected broadcast refresh to trigger HTTP heartbeat")
	}

	sendBroadcast("monitoring", map[string]any{"monitoring": false})
	deadline = time.Now().Add(2 * time.Second)
	for !rep.isPaused() && time.Now().Before(deadline) {
		time.Sleep(15 * time.Millisecond)
	}
	if !rep.isPaused() {
		t.Errorf("expected broadcast monitoring=false to pause reporter")
	}

	sendBroadcast("target_version", map[string]any{"target_version": "v1.2.3"})
	deadline = time.Now().Add(2 * time.Second)
	for up.GetStatus().TargetVersion != "v1.2.3" && time.Now().Before(deadline) {
		time.Sleep(15 * time.Millisecond)
	}
	if got := up.GetStatus().TargetVersion; got != "v1.2.3" {
		t.Errorf("TargetVersion = %q, want v1.2.3", got)
	}
}

func TestNormalizeBranchID(t *testing.T) {
	cases := []struct {
		name  string
		input string
		want  string
	}{
		{name: "empty", input: "", want: ""},
		{name: "whitespace", input: "   ", want: ""},
		{name: "placeholder", input: "branch_default", want: ""},
		{name: "placeholder upper", input: "BRANCH_DEFAULT", want: ""},
		{name: "placeholder padded", input: "  branch_default  ", want: ""},
		{name: "real branch", input: "3a67c333-44fc-4b86-9f05-cff678772788", want: "3a67c333-44fc-4b86-9f05-cff678772788"},
		{name: "real branch padded", input: "  branch_1  ", want: "branch_1"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := normalizeBranchID(tc.input); got != tc.want {
				t.Errorf("normalizeBranchID(%q) = %q, want %q", tc.input, got, tc.want)
			}
		})
	}
}

func TestRealtimeJoinPayloadIsPrivateChannel(t *testing.T) {
	var joinPayload atomic.Value
	joinReady := make(chan struct{})

	upgrader := websocket.Upgrader{CheckOrigin: func(*http.Request) bool { return true }}

	var wsServerURL string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/print-agent/realtime":
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(RealtimeBootstrap{
				Enabled:     true,
				URL:         wsServerURL,
				APIKey:      "anon_key_test",
				AccessToken: "jwt_tenant_1",
				Channel:     "print-agent:tenant_1:branch_1",
				PresenceKey: "caja-1",
			})
		case "/realtime/v1/websocket":
			c, err := upgrader.Upgrade(w, r, nil)
			if err != nil {
				t.Errorf("upgrade: %v", err)
				return
			}
			defer c.Close()

			for {
				_, raw, err := c.ReadMessage()
				if err != nil {
					return
				}
				var msg phoenixMsg
				if json.Unmarshal(raw, &msg) != nil {
					continue
				}
				if msg.Event == "phx_join" {
					joinPayload.Store(msg.Payload)
					select {
					case <-joinReady:
					default:
						close(joinReady)
					}
					_ = c.WriteJSON(map[string]any{
						"topic":   msg.Topic,
						"event":   "phx_reply",
						"ref":     msg.Ref,
						"payload": map[string]any{"status": "ok", "response": map[string]any{}},
					})
				}
			}
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	wsServerURL = "ws" + strings.TrimPrefix(srv.URL, "http") + "/realtime/v1/websocket"

	cfgPath := filepath.Join(t.TempDir(), "printers.json")
	store, err := config.Load(cfgPath, true)
	if err != nil {
		t.Fatalf("config.Load: %v", err)
	}
	cfg := store.Get()
	cfg.Tenant = config.Tenant{ID: "tenant_1", BranchID: "branch_1"}
	cfg.Telemetry = config.Telemetry{
		Enabled:     true,
		EndpointURL: srv.URL + "/api/print-agent/heartbeat",
		Token:       "tok_1",
		IntervalSec: 10,
	}
	if err := store.Replace(cfg); err != nil {
		t.Fatalf("store.Replace: %v", err)
	}

	rep := New(Deps{Config: store, RealtimeHeartbeat: 30 * time.Millisecond})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go rep.Run(ctx)

	select {
	case <-joinReady:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for phx_join")
	}

	raw, _ := joinPayload.Load().(json.RawMessage)
	if len(raw) == 0 {
		t.Fatal("no phx_join payload captured")
	}

	var payload struct {
		Config      map[string]any `json:"config"`
		AccessToken string         `json:"access_token"`
	}
	if err := json.Unmarshal(raw, &payload); err != nil {
		t.Fatalf("decode join payload: %v", err)
	}

	// The channel MUST be private, otherwise the SaaS broadcasts (private=true)
	// are silently dropped and tenant isolation is not enforced.
	private, ok := payload.Config["private"].(bool)
	if !ok || !private {
		t.Errorf("config.private = %v, want true (join payload: %s)", payload.Config["private"], string(raw))
	}
	if _, ok := payload.Config["broadcast"]; !ok {
		t.Errorf("config.broadcast missing in join payload: %s", string(raw))
	}
	if _, ok := payload.Config["presence"]; !ok {
		t.Errorf("config.presence missing in join payload: %s", string(raw))
	}
	// access_token must be a top-level sibling of config, not nested inside it.
	if payload.AccessToken != "jwt_tenant_1" {
		t.Errorf("access_token = %q, want jwt_tenant_1", payload.AccessToken)
	}
	if _, nested := payload.Config["access_token"]; nested {
		t.Errorf("access_token must not be nested inside config: %s", string(raw))
	}
}

func TestRealtimeBootstrapSendsRawBranchID(t *testing.T) {
	var gotBody atomic.Value
	ready := make(chan struct{})

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/print-agent/realtime" {
			http.NotFound(w, r)
			return
		}
		body, _ := io.ReadAll(r.Body)
		gotBody.Store(string(body))
		select {
		case <-ready:
		default:
			close(ready)
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(RealtimeBootstrap{Enabled: false})
	}))
	defer srv.Close()

	// The agent token is HMAC-bound to the branch the agent was configured with,
	// so the raw branch id must be sent. The server normalizes "branch_default"
	// on its side; normalizing here would break the token verification (401).
	cases := []struct {
		name       string
		configured string
		want       string
	}{
		{name: "placeholder sent verbatim", configured: "branch_default", want: "branch_default"},
		{name: "empty stays empty", configured: "", want: ""},
		{name: "real branch preserved", configured: "branch_1", want: "branch_1"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rep := New(Deps{})
			cfg := config.Config{
				Tenant: config.Tenant{ID: "tenant_1", BranchID: tc.configured},
			}
			_, err := rep.fetchRealtimeBootstrap(context.Background(), srv.URL+"/api/print-agent/realtime", cfg)
			if err != nil {
				t.Fatalf("fetchRealtimeBootstrap: %v", err)
			}

			select {
			case <-ready:
			case <-time.After(2 * time.Second):
				t.Fatal("bootstrap request never reached the server")
			}

			raw, _ := gotBody.Load().(string)
			var body struct {
				Tenant struct {
					BranchID string `json:"branch_id"`
				} `json:"tenant"`
			}
			if err := json.Unmarshal([]byte(raw), &body); err != nil {
				t.Fatalf("decode bootstrap body: %v", err)
			}
			if body.Tenant.BranchID != tc.want {
				t.Errorf("tenant.branch_id = %q, want %q (body: %s)", body.Tenant.BranchID, tc.want, raw)
			}
		})
	}
}

func TestFetchRealtimeBootstrap404FallsBack(t *testing.T) {
	srv := httptest.NewServer(http.NotFoundHandler())
	defer srv.Close()

	rep := New(Deps{})
	boot, err := rep.fetchRealtimeBootstrap(context.Background(), srv.URL+"/api/print-agent/realtime", config.Config{})
	if err != nil {
		t.Fatalf("expected nil error on 404, got %v", err)
	}
	if boot != nil {
		t.Fatalf("expected nil bootstrap on 404, got %+v", boot)
	}
}
