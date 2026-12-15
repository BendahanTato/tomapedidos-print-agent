// Command print-agent is the local print service for tomaPedidos. It binds
// to 127.0.0.1 only and exposes a small JSON API that the cashier browser
// hits to print comandas silently, without window.print() or any cloud
// relay.
//
// Subcommands:
//
//	print-agent start                      run in foreground (default if none given)
//	print-agent version                    print build version
//	print-agent init-config [path]         write a starter config to path (default ./configs/printers.json)
//	print-agent doctor                     print environment diagnostics
//
// M1 supports the start subcommand plus network (TCP 9100) and file printers.
// M2 will add USB via OS spooler. M3 will replace the in-memory queue with
// SQLite. M5 will ship the embedded web panel. M7 will add real service
// mode (launchd / systemd / SCM).
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/tomapedidos/print-agent/internal/config"
	"github.com/tomapedidos/print-agent/internal/eventbus"
	"github.com/tomapedidos/print-agent/internal/logging"
	"github.com/tomapedidos/print-agent/internal/printer"
	"github.com/tomapedidos/print-agent/internal/printtemplate"
	"github.com/tomapedidos/print-agent/internal/queue"
	"github.com/tomapedidos/print-agent/internal/server"
	"github.com/tomapedidos/print-agent/internal/service"
	"github.com/tomapedidos/print-agent/internal/telemetry"
	"github.com/tomapedidos/print-agent/internal/updater"
	"github.com/tomapedidos/print-agent/internal/version"
)

const (
	defaultConfigPath = "./configs/printers.json"
	defaultLogLevel   = "info"
)

func main() {
	if isSvc, _ := service.IsWindowsService(); isSvc {
		args := os.Args[1:]
		if len(args) > 0 && args[0] == "start" {
			args = args[1:]
		}
		runService(args)
		return
	}

	if len(os.Args) < 2 {
		runStart(os.Args[1:], os.Stdout, os.Stderr)
		return
	}
	switch os.Args[1] {
	case "version", "--version", "-v":
		fmt.Println(version.String())
	case "init-config":
		runInitConfig(os.Args[2:])
	case "render-layout":
		runRenderLayout(os.Args[2:])
	case "doctor":
		runDoctor(os.Args[2:])
	case "update", "self-update":
		runSelfUpdate(os.Args[2:])
	case "start":
		runStart(os.Args[2:], os.Stdout, os.Stderr)
	case "install":
		runServiceInstall(os.Args[2:])
	case "uninstall":
		runServiceUninstall(os.Args[2:])
	case "start-svc":
		runServiceStart(os.Args[2:])
	case "stop-svc":
		runServiceStop(os.Args[2:])
	case "status-svc":
		runServiceStatus(os.Args[2:])
	case "help", "--help", "-h":
		printHelp()
	default:
		// Allow `./print-agent` with no subcommand (legacy).
		if strings.HasPrefix(os.Args[1], "-") {
			runStart(os.Args[1:], os.Stdout, os.Stderr)
			return
		}
		fmt.Fprintf(os.Stderr, "unknown subcommand %q\n\n", os.Args[1])
		printHelp()
		os.Exit(2)
	}
}

func printHelp() {
	fmt.Print(`print-agent — TomaPedidos local print service

Subcommands:
  start [flags]           Run the agent in the foreground (default).
  version                Print version and exit.
  init-config [path]     Write a starter config to path.
  doctor                 Print environment diagnostics.
  render-layout          Resolve a declarative template into canonical layout JSON.
  update [--version tag] Download, verify SHA256, and replace binary.
  help                   Print this help.
  install   [--config]   Install as OS service (launchd / systemd / SCM).
  uninstall              Remove OS service registration.
  start-svc              Start the installed service.
  stop-svc               Stop the running service.
  status-svc             Print the service state.

Flags for start:
  --config <path>        Path to config JSON (default ./configs/printers.json)
  --port <n>             Override listen port
  --bind <ip>            Override bind address (default 127.0.0.1)
  --log-level <name>     debug | info | warn | error (default info)
`)
}

func runInitConfig(args []string) {
	fs := flag.NewFlagSet("init-config", flag.ExitOnError)
	path := fs.String("config", defaultConfigPath, "path to write the starter config")
	_ = fs.Parse(args)
	cfg := config.Default()
	if filepath.IsAbs(*path) && strings.EqualFold(filepath.Base(filepath.Dir(*path)), "config") {
		cfg.Queue.PersistPath = filepath.Join(filepath.Dir(filepath.Dir(*path)), "data", "jobs.db")
	}
	if err := os.MkdirAll(filepath.Dir(*path), 0o755); err != nil {
		fmt.Fprintf(os.Stderr, "create dir: %v\n", err)
		os.Exit(1)
	}
	if _, err := os.Stat(*path); err == nil {
		fmt.Fprintf(os.Stderr, "refusing to overwrite existing %s\n", *path)
		os.Exit(1)
	}
	b, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		fmt.Fprintf(os.Stderr, "marshal: %v\n", err)
		os.Exit(1)
	}
	if err := os.WriteFile(*path, b, 0o644); err != nil {
		fmt.Fprintf(os.Stderr, "write: %v\n", err)
		os.Exit(1)
	}
	fmt.Printf("wrote starter config to %s\n", *path)
}

func runRenderLayout(args []string) {
	fs := flag.NewFlagSet("render-layout", flag.ExitOnError)
	input := fs.String("input", "", "path to render envelope JSON")
	columns := fs.Int("columns", 0, "effective printer columns")
	printableWidthDots := fs.Int("printable-width-dots", 0, "printable raster width in dots")
	_ = fs.Parse(args)
	if *input == "" {
		fmt.Fprintln(os.Stderr, "--input is required")
		os.Exit(2)
	}
	raw, err := os.ReadFile(*input)
	if err != nil {
		fmt.Fprintf(os.Stderr, "read input: %v\n", err)
		os.Exit(1)
	}
	layout, err := printtemplate.RenderEnvelopeToLayout(raw, *columns, *printableWidthDots)
	if err != nil {
		fmt.Fprintf(os.Stderr, "render layout: %v\n", err)
		os.Exit(1)
	}
	encoded, err := printtemplate.MarshalCanonicalLayout(layout)
	if err != nil {
		fmt.Fprintf(os.Stderr, "marshal layout: %v\n", err)
		os.Exit(1)
	}
	if _, err := os.Stdout.Write(encoded); err != nil {
		fmt.Fprintf(os.Stderr, "write layout: %v\n", err)
		os.Exit(1)
	}
}

func runDoctor(args []string) {
	fs := flag.NewFlagSet("doctor", flag.ContinueOnError)
	configPath := fs.String("config", "", "path to config JSON")
	_ = fs.Parse(args)

	fmt.Printf("print-agent %s\n", version.String())
	fmt.Printf("go:       %s\n", runtime.Version())
	fmt.Printf("platform: %s/%s\n", runtime.GOOS, runtime.GOARCH)
	if exe, err := os.Executable(); err == nil {
		fmt.Printf("binary:   %s\n", exe)
	}
	if hasLoopback() {
		fmt.Println("loopback: ok")
	} else {
		fmt.Println("loopback: FAILED to bind 127.0.0.1 (check firewall/antivirus)")
	}

	svcState, svcErr := service.New().Status()
	if svcErr != nil {
		fmt.Printf("service:  %s (%v)\n", svcState, svcErr)
	} else {
		fmt.Printf("service:  %s (%s)\n", svcState, service.Label)
	}

	cfgFile := *configPath
	if cfgFile == "" {
		cfgFile = defaultDoctorConfigPath()
	}
	listenPort := 4510
	logFile := defaultWindowsLogPath()
	cfgStore, err := config.Load(cfgFile, false)
	if err != nil {
		fmt.Printf("config:   ERROR (%s): %v\n", cfgFile, err)
	} else {
		cfg := cfgStore.Get()
		listenPort = cfg.Port
		if cfg.LogFile != "" {
			logFile = cfg.LogFile
		}
		fmt.Printf("config:   ok (%s, %d printer(s))\n", cfgFile, len(cfg.Printers))
		for _, p := range cfg.Printers {
			target := p.SystemName
			if p.Type == "network" {
				target = fmt.Sprintf("%s:%d", p.Host, p.Port)
			} else if p.Type == "file" {
				target = p.FilePath
			}
			fmt.Printf("  - [%s] type=%s target=%q\n", p.ID, p.Type, target)
		}
	}

	healthURL := fmt.Sprintf("http://127.0.0.1:%d/health", listenPort)
	client := &http.Client{Timeout: 2 * time.Second}
	resp, err := client.Get(healthURL)
	if err != nil {
		fmt.Printf("health:   UNREACHABLE (%s: %v)\n", healthURL, err)
	} else {
		defer resp.Body.Close()
		var hr server.HealthResponse
		if decErr := json.NewDecoder(resp.Body).Decode(&hr); decErr != nil {
			fmt.Printf("health:   HTTP %d (invalid JSON: %v)\n", resp.StatusCode, decErr)
		} else {
			fmt.Printf("health:   ok (version=%s uptime=%ds)\n", hr.Version, hr.UptimeSec)
			for _, p := range hr.Printers {
				errSuffix := ""
				if p.LastError != "" {
					errSuffix = " error=" + p.LastError
				}
				fmt.Printf("  - live [%s] status=%s queue=%d%s\n", p.ID, p.Status, p.QueueDepth, errSuffix)
			}
			if hr.Telemetry != nil {
				fmt.Printf("telemetry: enabled=%v last_status=%d last_err=%q\n", hr.Telemetry.Enabled, hr.Telemetry.LastStatusCode, hr.Telemetry.LastError)
			}
			if hr.Updater != nil {
				fmt.Printf("updater:   enabled=%v available=%q last_err=%q\n", hr.Updater.Enabled, hr.Updater.AvailableVersion, hr.Updater.LastError)
			}
		}
	}

	detCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	detected, detErr := server.DetectSystemPrinters(detCtx)
	if detErr != nil {
		fmt.Printf("spooler:  ERROR (%v)\n", detErr)
	} else if len(detected) == 0 {
		fmt.Println("spooler:  0 system printers detected")
	} else {
		fmt.Printf("spooler:  %d system printer(s) detected\n", len(detected))
		for _, dp := range detected {
			fmt.Printf("  - %q (driver=%q suggested=%s)\n", dp.Name, dp.MakeAndModel, dp.SuggestedType)
		}
	}

	if logFile != "" {
		if data, readErr := os.ReadFile(logFile); readErr == nil {
			lines := strings.Split(strings.TrimRight(string(data), "\r\n"), "\n")
			start := 0
			if len(lines) > 10 {
				start = len(lines) - 10
			}
			fmt.Printf("log tail (%s):\n", logFile)
			for _, l := range lines[start:] {
				if strings.TrimSpace(l) != "" {
					fmt.Printf("  %s\n", l)
				}
			}
		}
	}
}

func defaultDoctorConfigPath() string {
	if _, err := os.Stat(defaultConfigPath); err == nil {
		return defaultConfigPath
	}
	if runtime.GOOS == "windows" {
		pd := windowsProgramData()
		candidate := filepath.Join(pd, "Tomapedidos", "config", "printers.json")
		if _, err := os.Stat(candidate); err == nil {
			return candidate
		}
	}
	return defaultConfigPath
}

func defaultWindowsLogPath() string {
	if runtime.GOOS != "windows" {
		return ""
	}
	return filepath.Join(windowsProgramData(), "Tomapedidos", "logs", "print-agent.log")
}

func windowsProgramData() string {
	pd := os.Getenv("ProgramData")
	if pd == "" {
		pd = os.Getenv("PROGRAMDATA")
	}
	if pd == "" {
		pd = `C:\ProgramData`
	}
	return pd
}

func hasLoopback() bool {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return false
	}
	_ = l.Close()
	return true
}

func runService(args []string) {
	fs := flag.NewFlagSet("service", flag.ContinueOnError)
	configPath := fs.String("config", defaultConfigPath, "path to config JSON")
	port := fs.Int("port", 0, "override listen port")
	bind := fs.String("bind", "", "override bind address")
	logLevel := fs.String("log-level", defaultLogLevel, "log level (debug|info|warn|error)")
	_ = fs.Parse(args)

	_ = service.RunAsService(service.Label, func(ctx context.Context) error {
		return runAgent(ctx, *configPath, *port, *bind, *logLevel, os.Stdout, os.Stderr)
	})
}

func runStart(args []string, stdout, stderr *os.File) {
	fs := flag.NewFlagSet("start", flag.ExitOnError)
	configPath := fs.String("config", defaultConfigPath, "path to config JSON")
	port := fs.Int("port", 0, "override listen port")
	bind := fs.String("bind", "", "override bind address")
	logLevel := fs.String("log-level", defaultLogLevel, "log level (debug|info|warn|error)")
	_ = fs.Parse(args)

	ctx, cancel := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer cancel()

	if err := runAgent(ctx, *configPath, *port, *bind, *logLevel, stdout, stderr); err != nil {
		fmt.Fprintf(stderr, "agent failed: %v\n", err)
		os.Exit(1)
	}
}

func runAgent(ctx context.Context, configPath string, port int, bind string, logLevel string, stdout, stderr io.Writer) error {
	level := logging.Level(logLevel)
	isWindowsService, _ := service.IsWindowsService()
	logPath := ""
	if isWindowsService {
		logPath = defaultWindowsLogPath()
	}
	logRing := logging.NewRingBuffer(120, 40)
	log, logCloser := openAgentLogger(level, logPath, logRing)
	defer func() {
		if logCloser != nil {
			if err := logCloser.Close(); err != nil {
				log.Warn("log sink close failed", slog.String("error", err.Error()))
			}
		}
	}()

	cfgStore, err := config.Load(configPath, true)
	if err != nil {
		log.Error("config load failed", slog.String("error", err.Error()))
		fmt.Fprintf(stderr, "config load failed: %v\n", err)
		return err
	}
	cfg := cfgStore.Get()
	if cfg.LogFile != "" && cfg.LogFile != logPath {
		newLog, newCloser := openAgentLogger(level, cfg.LogFile, logRing)
		if logCloser != nil {
			if closeErr := logCloser.Close(); closeErr != nil {
				newLog.Warn("previous log sink close failed", slog.String("error", closeErr.Error()))
			}
		}
		log, logCloser, logPath = newLog, newCloser, cfg.LogFile
	}
	log.Info("config loaded", slog.String("path", cfgStore.Path()))

	listenHost := cfg.Bind
	if bind != "" {
		listenHost = bind
	}
	listenPort := cfg.Port
	if port > 0 {
		listenPort = port
	}

	reg := printer.NewRegistry()
	for _, p := range cfg.Printers {
		pr, info, perr := printer.NewFromConfig(ctx, p)
		if perr != nil {
			log.Warn("printer init failed",
				slog.String("printer", p.ID),
				slog.String("error", perr.Error()),
			)
		}
		if pr != nil {
			reg.Add(pr, info)
		}
		// If pr is nil the printer is shown as offline by NewFromConfig
		// already (network printer that refused to connect). We still
		// want it visible in /printers so the operator knows it exists.
		if pr == nil {
			// Try a minimal stub so the registry has something to call
			// (the heartbeat will keep the status as offline).
			//
			// In M2/M3 we will handle USB cold-start with proper
			// reconnect logic. For M1 we accept the printer as visible
			// but unable to write.
			log.Info("printer registered as offline",
				slog.String("printer", p.ID),
				slog.String("reason", perr.Error()),
			)
		}
	}

	bus := eventbus.New()

	persistPath := cfg.Queue.PersistPath
	if isWindowsService && (persistPath == "./data/jobs.db" || persistPath == `.\data\jobs.db`) {
		// Windows services start in System32 where relative ./data/jobs.db fails.
		persistPath = filepath.Join(windowsProgramData(), "Tomapedidos", "data", "jobs.db")
	}
	q, err := queue.New(cfg.Queue.MaxRetries, cfg.Queue.DedupWindow, persistPath, log, bus)
	if err != nil {
		log.Error("queue init failed", slog.String("error", err.Error()))
		fmt.Fprintf(stderr, "queue init failed: %v\n", err)
		return err
	}
	defer func() {
		if err := q.Close(); err != nil {
			log.Warn("queue close failed", slog.String("error", err.Error()))
		}
	}()
	for id := range reg.Printers() {
		reg.SetQueueDepth(id, 0)
	}

	startedAt := time.Now()
	agentCtx, agentCancel := context.WithCancel(ctx)
	defer agentCancel()

	var restartForUpdate atomic.Bool
	exePath, _ := os.Executable()

	// Worker pool drains the queue. Start synchronously before serving HTTP so
	// PUT /config hot-reloads always attach to the agent's root context.
	pool := queue.NewPool(q, reg, cfg.Queue, log)
	pool.Start(agentCtx)
	go pool.Run(agentCtx)

	// Heartbeat keeps Status fresh.
	go printer.Heartbeat(agentCtx, reg, log, 10*time.Second, bus)

	up := updater.New(updater.Options{
		CurrentVersion: version.Version,
		ExePath:        exePath,
		ConfigFn:       func() config.AutoUpdate { return cfgStore.Get().AutoUpdate },
		IsIdle: func() bool {
			for _, j := range q.List(25, "") {
				if j.Status == queue.StatusPrinting || j.Status == queue.StatusQueued {
					return false
				}
			}
			return true
		},
		OnRestart: func() {
			restartForUpdate.Store(true)
			// Delay briefly so any in-flight HTTP response flushes cleanly.
			time.AfterFunc(300*time.Millisecond, agentCancel)
		},
		Log: log,
	})
	go up.Run(agentCtx)

	rep := telemetry.New(telemetry.Deps{
		Config:      cfgStore,
		Registry:    reg,
		Queue:       q,
		Updater:     up,
		LogRing:     logRing,
		LogFilePath: func() string { return logPath },
		DetectPrinters: func(dCtx context.Context) []telemetry.SpoolerPrinter {
			raw, err := server.DetectSystemPrinters(dCtx)
			if err != nil || len(raw) == 0 {
				return nil
			}
			out := make([]telemetry.SpoolerPrinter, 0, len(raw))
			for _, p := range raw {
				out = append(out, telemetry.SpoolerPrinter{
					Name:          p.Name,
					MakeAndModel:  p.MakeAndModel,
					SuggestedType: p.SuggestedType,
				})
			}
			return out
		},
		StartedAt: startedAt,
		Log:       log,
	})
	go rep.Run(agentCtx)

	mux := server.New(server.Deps{
		Config:    cfgStore,
		Registry:  reg,
		Queue:     q,
		Pool:      pool,
		Telemetry: rep,
		Updater:   up,
		EventBus:  bus,
		Log:       log,
		StartedAt: startedAt,
	})

	addr := fmt.Sprintf("%s:%d", listenHost, listenPort)
	srv := &http.Server{
		Addr:              addr,
		Handler:           mux,
		ReadHeaderTimeout: 5 * time.Second,
	}

	listener, err := net.Listen("tcp", addr)
	if err != nil {
		log.Error("listen failed", slog.String("addr", addr), slog.String("error", err.Error()))
		fmt.Fprintf(stderr, "listen %s: %v\n", addr, err)
		return err
	}
	log.Info("listening", slog.String("addr", addr))

	go func() {
		<-agentCtx.Done()
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = srv.Shutdown(shutdownCtx)
	}()

	if err := srv.Serve(listener); err != nil && !errors.Is(err, http.ErrServerClosed) {
		log.Error("server crashed", slog.String("error", err.Error()))
		return err
	}
	if restartForUpdate.Load() {
		log.Info("restarting service to apply updated binary")
		return updater.ErrRestartRequired
	}
	log.Info("bye")
	return nil
}

func openAgentLogger(level slog.Level, path string, ring *logging.RingBuffer) (*slog.Logger, io.Closer) {
	stdoutSink := io.Writer(os.Stdout)
	if ring != nil {
		stdoutSink = io.MultiWriter(os.Stdout, ring)
	}
	if path == "" {
		return logging.NewWithWriter(level, "print-agent", version.Version, stdoutSink), nil
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		log := logging.NewWithWriter(level, "print-agent", version.Version, stdoutSink)
		log.Error("could not create log directory; falling back to stdout",
			slog.String("path", path),
			slog.String("error", err.Error()),
		)
		return log, nil
	}
	fw, err := logging.NewRotatingFileWriter(path, 0)
	if err != nil {
		log := logging.NewWithWriter(level, "print-agent", version.Version, stdoutSink)
		log.Error("could not open log file; falling back to stdout",
			slog.String("path", path),
			slog.String("error", err.Error()),
		)
		return log, nil
	}
	var sink io.Writer = fw
	if ring != nil {
		sink = io.MultiWriter(fw, ring)
	}
	return logging.NewWithWriter(level, "print-agent", version.Version, sink), fw
}

// ---------------------------------------------------------------------------
// Service subcommands (M7: launchd / systemd / SCM)
// ---------------------------------------------------------------------------

func runServiceInstall(args []string) {
	fs := flag.NewFlagSet("install", flag.ExitOnError)
	configPath := fs.String("config", "", "path to config JSON")
	_ = fs.Parse(args)
	cfgFile := *configPath
	if cfgFile == "" {
		if runtime.GOOS == "windows" {
			cfgFile = filepath.Join(windowsProgramData(), "Tomapedidos", "config", "printers.json")
		} else {
			cfgFile = defaultConfigPath
		}
	}
	exe, _ := os.Executable()
	if err := service.New().Install(exe, cfgFile); err != nil {
		fmt.Fprintf(os.Stderr, "install failed: %v\n", err)
		os.Exit(1)
	}
	fmt.Println("service installed")
}

func runServiceUninstall(_ []string) {
	if err := service.New().Uninstall(); err != nil {
		fmt.Fprintf(os.Stderr, "uninstall failed: %v\n", err)
		os.Exit(1)
	}
	fmt.Println("service uninstalled")
}

func runServiceStart(_ []string) {
	if err := service.New().Start(); err != nil {
		fmt.Fprintf(os.Stderr, "start failed: %v\n", err)
		os.Exit(1)
	}
	fmt.Println("service started")
}

func runServiceStop(_ []string) {
	if err := service.New().Stop(); err != nil {
		fmt.Fprintf(os.Stderr, "stop failed: %v\n", err)
		os.Exit(1)
	}
	fmt.Println("service stopped")
}

func runSelfUpdate(args []string) {
	fs := flag.NewFlagSet("update", flag.ExitOnError)
	targetVer := fs.String("version", "latest", "target release tag (e.g. v0.4.1 or latest)")
	repo := fs.String("repo", config.DefaultUpdateRepo, "GitHub owner/repo")
	_ = fs.Parse(args)

	exePath, err := os.Executable()
	if err != nil {
		fmt.Fprintf(os.Stderr, "resolve executable: %v\n", err)
		os.Exit(1)
	}
	up := updater.New(updater.Options{
		CurrentVersion: version.Version,
		ExePath:        exePath,
		ConfigFn: func() config.AutoUpdate {
			return config.AutoUpdate{Enabled: true, Repo: *repo}
		},
	})
	forceExact := *targetVer != "" && *targetVer != "latest"
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	updated, err := up.Apply(ctx, *targetVer, forceExact)
	if err != nil {
		fmt.Fprintf(os.Stderr, "update failed: %v\n", err)
		os.Exit(1)
	}
	if !updated {
		fmt.Printf("already up to date (%s)\n", version.Version)
		return
	}
	fmt.Println("binary updated; if running as a service, restart it with: print-agent stop-svc && print-agent start-svc")
}

func runServiceStatus(_ []string) {
	s, err := service.New().Status()
	if err != nil {
		fmt.Fprintf(os.Stderr, "status check failed: %v\n", err)
		os.Exit(1)
	}
	fmt.Println(s)
}
