//go:build !windows

package telemetry

import (
	"context"
	"os/exec"
	"runtime"
	"strings"
	"sync"
	"time"
)

var (
	unixVerOnce   sync.Once
	cachedUnixVer string
)

func collectPlatformInfo() (osVersion string, isService bool, spoolerStatus string) {
	unixVerOnce.Do(func() {
		cachedUnixVer = readUnixVersionString()
	})
	return cachedUnixVer, false, queryCUPSStatus()
}

func readUnixVersionString() string {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if runtime.GOOS == "darwin" {
		if out, err := exec.CommandContext(ctx, "sw_vers", "-productVersion").Output(); err == nil {
			v := strings.TrimSpace(string(out))
			if v != "" {
				return "macOS " + v
			}
		}
	}
	if out, err := exec.CommandContext(ctx, "uname", "-sr").Output(); err == nil {
		v := strings.TrimSpace(string(out))
		if v != "" {
			return v
		}
	}
	return runtime.GOOS
}

func queryCUPSStatus() string {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "lpstat", "-r").CombinedOutput()
	if err != nil {
		return "stopped"
	}
	lower := strings.ToLower(string(out))
	if strings.Contains(lower, "is running") || strings.Contains(lower, "en ejecución") {
		return "running"
	}
	return "unknown"
}
