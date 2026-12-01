//go:build windows

package telemetry

import (
	"fmt"
	"strconv"
	"strings"
	"sync"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
	"golang.org/x/sys/windows/svc"
)

var (
	winVerOnce   sync.Once
	cachedWinVer string
)

func collectPlatformInfo() (osVersion string, isService bool, spoolerStatus string) {
	winVerOnce.Do(func() {
		cachedWinVer = readWindowsVersionString()
	})
	isSvc, _ := svc.IsWindowsService()
	return cachedWinVer, isSvc, queryWindowsSpoolerStatus()
}

func readWindowsVersionString() string {
	k, err := registry.OpenKey(registry.LOCAL_MACHINE, `SOFTWARE\Microsoft\Windows NT\CurrentVersion`, registry.QUERY_VALUE)
	if err != nil {
		return "Windows"
	}
	defer k.Close()

	productName, _, _ := k.GetStringValue("ProductName")
	displayVer, _, _ := k.GetStringValue("DisplayVersion")
	if displayVer == "" {
		displayVer, _, _ = k.GetStringValue("ReleaseId")
	}
	buildStr, _, _ := k.GetStringValue("CurrentBuildNumber")
	if buildStr == "" {
		buildStr, _, _ = k.GetStringValue("CurrentBuild")
	}

	// Microsoft keeps ProductName="Windows 10 ..." in the registry on Windows 11;
	// builds >= 22000 are Windows 11.
	if buildNum, err := strconv.Atoi(strings.TrimSpace(buildStr)); err == nil && buildNum >= 22000 {
		productName = strings.Replace(productName, "Windows 10", "Windows 11", 1)
	}
	if productName == "" {
		productName = "Windows"
	}

	parts := []string{strings.TrimSpace(productName)}
	if displayVer != "" {
		parts = append(parts, strings.TrimSpace(displayVer))
	}
	if buildStr != "" {
		parts = append(parts, fmt.Sprintf("(Build %s)", strings.TrimSpace(buildStr)))
	}
	return strings.Join(parts, " ")
}

// queryWindowsSpoolerStatus checks the Windows Print Spooler ("Spooler") using
// minimal read-only SCM permissions so virtual service accounts succeed.
func queryWindowsSpoolerStatus() string {
	scm, err := windows.OpenSCManager(nil, nil, windows.SC_MANAGER_CONNECT)
	if err != nil {
		return "unknown"
	}
	defer windows.CloseServiceHandle(scm)

	namePtr, err := windows.UTF16PtrFromString("Spooler")
	if err != nil {
		return "unknown"
	}
	h, err := windows.OpenService(scm, namePtr, windows.SERVICE_QUERY_STATUS)
	if err != nil {
		return "not_found"
	}
	defer windows.CloseServiceHandle(h)

	var st windows.SERVICE_STATUS
	if err := windows.QueryServiceStatus(h, &st); err != nil {
		return "unknown"
	}
	switch st.CurrentState {
	case windows.SERVICE_RUNNING:
		return "running"
	case windows.SERVICE_STOPPED:
		return "stopped"
	case windows.SERVICE_START_PENDING, windows.SERVICE_STOP_PENDING:
		return "transitioning"
	default:
		return "unknown"
	}
}
