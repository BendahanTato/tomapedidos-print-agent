package telemetry

import (
	"net"
	"os"
	"os/user"
	"runtime"
	"strings"
	"time"
)

// SystemInfo carries host environment details useful for remote troubleshooting
// in Superadmin (exact Windows edition/build, Spooler service health, LAN IPs,
// service account, memory, and timezone).
type SystemInfo struct {
	OSVersion     string   `json:"os_version,omitempty"`
	IsService     bool     `json:"is_service"`
	RunAsUser     string   `json:"run_as_user,omitempty"`
	SpoolerStatus string   `json:"spooler_status,omitempty"`
	LocalIPs      []string `json:"local_ips,omitempty"`
	MemAllocMB    uint64   `json:"mem_alloc_mb"`
	NumCPU        int      `json:"num_cpu"`
	Timezone      string   `json:"timezone,omitempty"`
}

func collectSystemInfo() SystemInfo {
	var ms runtime.MemStats
	runtime.ReadMemStats(&ms)

	tzName, tzOffset := time.Now().Zone()
	tz := tzName
	if loc := time.Now().Location(); loc != nil && loc.String() != "" && loc.String() != "Local" {
		tz = loc.String()
	} else if tz == "" {
		tz = formatUTCOffset(tzOffset)
	}

	osVer, isSvc, spooler := collectPlatformInfo()

	return SystemInfo{
		OSVersion:     osVer,
		IsService:     isSvc,
		RunAsUser:     currentProcessUser(),
		SpoolerStatus: spooler,
		LocalIPs:      localIPv4Addresses(),
		MemAllocMB:    ms.Alloc / (1024 * 1024),
		NumCPU:        runtime.NumCPU(),
		Timezone:      tz,
	}
}

func currentProcessUser() string {
	if u, err := user.Current(); err == nil && u.Username != "" {
		return u.Username
	}
	domain := os.Getenv("USERDOMAIN")
	name := os.Getenv("USERNAME")
	if name == "" {
		name = os.Getenv("USER")
	}
	if domain != "" && name != "" {
		return domain + `\` + name
	}
	return name
}

func localIPv4Addresses() []string {
	addrs, err := net.InterfaceAddrs()
	if err != nil {
		return nil
	}
	var out []string
	for _, addr := range addrs {
		ipNet, ok := addr.(*net.IPNet)
		if !ok || ipNet.IP == nil || ipNet.IP.IsLoopback() {
			continue
		}
		ip4 := ipNet.IP.To4()
		if ip4 == nil || ip4.IsLinkLocalUnicast() {
			continue
		}
		out = append(out, ip4.String())
		if len(out) >= 5 {
			break
		}
	}
	return out
}

func formatUTCOffset(sec int) string {
	sign := "+"
	if sec < 0 {
		sign = "-"
		sec = -sec
	}
	hours := sec / 3600
	mins := (sec % 3600) / 60
	var b strings.Builder
	b.WriteString("UTC")
	b.WriteString(sign)
	if hours < 10 {
		b.WriteByte('0')
	}
	b.WriteString(itoaSmall(hours))
	b.WriteByte(':')
	if mins < 10 {
		b.WriteByte('0')
	}
	b.WriteString(itoaSmall(mins))
	return b.String()
}

func itoaSmall(n int) string {
	if n == 0 {
		return "0"
	}
	var digits [12]byte
	i := len(digits)
	for n > 0 {
		i--
		digits[i] = byte('0' + (n % 10))
		n /= 10
	}
	return string(digits[i:])
}
