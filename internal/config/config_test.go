package config

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func samplePrinter() Printer {
	return Printer{
		ID:               "cocina",
		Name:             "Cocina",
		Type:             "network",
		Host:             "192.168.1.30",
		Port:             9100,
		TimeoutMs:        5000,
		CodePage:         "cp850",
		CharsPerLine:     42,
		Cut:              "partial",
		ItemDoubleHeight: true,
	}
}

func TestLoadMissingCreatesDefault(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "nested", "printers.json")
	store, err := Load(path, true)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if store.Path() != path {
		t.Errorf("Path = %q, want %q", store.Path(), path)
	}
	cfg := store.Get()
	if len(cfg.Printers) != 0 {
		t.Errorf("expected default to start with 0 printers, got %d", len(cfg.Printers))
	}
	if cfg.Port != 4510 {
		t.Errorf("default port = %d, want 4510", cfg.Port)
	}
}

func TestConfigLogFileField(t *testing.T) {
	cfg := Default()
	if cfg.LogFile != "" {
		t.Fatalf("default log_file = %q, want empty", cfg.LogFile)
	}
	raw, err := json.Marshal(cfg)
	if err != nil {
		t.Fatalf("marshal default config: %v", err)
	}
	if strings.Contains(string(raw), `"log_file"`) {
		t.Fatalf("empty log_file should be omitted: %s", raw)
	}

	const path = `C:\logs\print-agent.log`
	var decoded Config
	configJSON, err := json.Marshal(map[string]string{"log_file": path})
	if err != nil {
		t.Fatalf("marshal log_file: %v", err)
	}
	if err := json.Unmarshal(configJSON, &decoded); err != nil {
		t.Fatalf("unmarshal log_file: %v", err)
	}
	if decoded.LogFile != path {
		t.Errorf("log_file = %q, want %q", decoded.LogFile, path)
	}
	decoded = Default()
	decoded.LogFile = path
	if err := decoded.Validate(); err != nil {
		t.Errorf("Validate with log_file: %v", err)
	}
}

func TestLoadMissingNoCreate(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "missing.json")
	if _, err := Load(path, false); err == nil {
		t.Errorf("expected error when file is absent and create=false")
	}
}

func TestValidateRejectsDuplicateID(t *testing.T) {
	cfg := Default()
	cfg.Printers = []Printer{samplePrinter(), samplePrinter()}
	if err := cfg.Validate(); err == nil {
		t.Errorf("expected duplicate id error")
	}
}

func TestValidateNetworkRequiresHostPort(t *testing.T) {
	cfg := Default()
	p := samplePrinter()
	p.Type = "network"
	p.Host = ""
	cfg.Printers = []Printer{p}
	if err := cfg.Validate(); err == nil {
		t.Errorf("expected missing host error")
	}
}

func TestValidateUSBRequiresSystemName(t *testing.T) {
	cfg := Default()
	p := samplePrinter()
	p.Type = "usb"
	p.SystemName = ""
	cfg.Printers = []Printer{p}
	if err := cfg.Validate(); err == nil {
		t.Errorf("expected missing system_name error")
	}
}

func TestValidateUnknownType(t *testing.T) {
	cfg := Default()
	p := samplePrinter()
	p.Type = "bluetooth"
	cfg.Printers = []Printer{p}
	if err := cfg.Validate(); err == nil {
		t.Errorf("expected unknown type error")
	}
}

func TestPrinterTimeoutDefaultAndValidation(t *testing.T) {
	cfg := Default()
	cfg.Printers = []Printer{samplePrinter()}
	if got, want := cfg.Printers[0].TimeoutMs, 5000; got != want {
		t.Errorf("default printer timeout_ms = %d, want %d", got, want)
	}
	if err := cfg.Validate(); err != nil {
		t.Fatalf("Validate default config: %v", err)
	}

	cfg.Printers[0].TimeoutMs = -1
	if err := cfg.Validate(); err == nil {
		t.Error("Validate accepted a negative printer timeout_ms")
	}
}

func TestReloadReadsFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "p.json")
	cfg := Default()
	p := samplePrinter()
	p.ID = "alpha"
	cfg.Printers = []Printer{p}
	if err := writeJSON(path, cfg); err != nil {
		t.Fatalf("write: %v", err)
	}
	store, err := Load(path, false)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if store.Get().Printers[0].ID != "alpha" {
		t.Fatalf("initial id = %q, want alpha", store.Get().Printers[0].ID)
	}
	cfg.Printers[0].ID = "beta"
	if err := writeJSON(path, cfg); err != nil {
		t.Fatalf("rewrite: %v", err)
	}
	if err := store.Reload(); err != nil {
		t.Fatalf("Reload: %v", err)
	}
	if store.Get().Printers[0].ID != "beta" {
		t.Errorf("after reload id = %q, want beta", store.Get().Printers[0].ID)
	}
}

func TestReplacePersists(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "p.json")
	store, err := Load(path, true)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	cfg := store.Get()
	p := samplePrinter()
	p.ID = "renamed"
	cfg.Printers = []Printer{p}
	if err := store.Replace(cfg); err != nil {
		t.Fatalf("Replace: %v", err)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read back: %v", err)
	}
	if !strings.Contains(string(raw), `"renamed"`) {
		t.Errorf("expected persisted file to contain renamed")
	}
}

func writeJSON(path string, cfg Config) error {
	b, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, b, 0o644)
}
