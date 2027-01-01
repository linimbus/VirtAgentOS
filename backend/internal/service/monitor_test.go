package service

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"virtagentos/internal/config"
	"virtagentos/internal/model"
)

func writeMonitorFixture(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func setupMonitorFixture(t *testing.T, root string, phase int) {
	t.Helper()
	proc := filepath.Join(root, "proc")
	sys := filepath.Join(root, "sys")
	// Phase 1 primes CPU/network deltas; phase 2 produces measurable deltas.
	cpuUser, cpuSys, cpuIdle := 200, 100, 1700
	cpu0User, cpu0Sys, cpu0Idle := 100, 50, 850
	cpu1User, cpu1Sys, cpu1Idle := 100, 50, 850
	if phase == 2 {
		cpuUser, cpuSys, cpuIdle = 600, 300, 3100
		cpu0User, cpu0Sys, cpu0Idle = 300, 150, 1550
		cpu1User, cpu1Sys, cpu1Idle = 300, 150, 1550
	}
	writeMonitorFixture(t, filepath.Join(proc, "stat"),
		"cpu  "+monitorItoa(cpuUser)+" 0 "+monitorItoa(cpuSys)+" "+monitorItoa(cpuIdle)+" 0 0 0 0 0 0\n"+
			"cpu0 "+monitorItoa(cpu0User)+" 0 "+monitorItoa(cpu0Sys)+" "+monitorItoa(cpu0Idle)+" 0 0 0 0 0 0\n"+
			"cpu1 "+monitorItoa(cpu1User)+" 0 "+monitorItoa(cpu1Sys)+" "+monitorItoa(cpu1Idle)+" 0 0 0 0 0 0\n")
	writeMonitorFixture(t, filepath.Join(proc, "meminfo"), `MemTotal:        8000000 kB
MemFree:         1000000 kB
MemAvailable:    6000000 kB
Buffers:          500000 kB
Cached:          2200000 kB
SwapTotal:       2000000 kB
SwapFree:        1500000 kB
`)
	rxBytes, txBytes := 1000, 500
	if phase == 2 {
		rxBytes, txBytes = 3000, 1500
	}
	writeMonitorFixture(t, filepath.Join(proc, "net", "dev"),
		"Inter-|   Receive                                                |  Transmit\n"+
			" face |bytes    packets errs drop fifo frame compressed multicast|bytes    packets errs drop fifo colls carrier compressed\n"+
			"  eth0: "+monitorItoa(rxBytes)+" 10 0 0 0 0 0 0 "+monitorItoa(txBytes)+" 20 0 0 0 0 0 0\n"+
			"    lo: 100 1 0 0 0 0 0 0 100 1 0 0 0 0 0 0\n")
	writeMonitorFixture(t, filepath.Join(proc, "loadavg"), "0.50 0.25 0.10 2/123 4567\n")
	writeMonitorFixture(t, filepath.Join(proc, "uptime"), "12345.67 23456.78\n")
	writeMonitorFixture(t, filepath.Join(proc, "cpuinfo"), `processor	: 0
vendor_id	: TestVendor
model name	: Test CPU Model
cpu cores	: 2
cache size	: 1024 KB
cpu MHz		: 2550.000

processor	: 1
vendor_id	: TestVendor
model name	: Test CPU Model
cpu cores	: 2
cache size	: 1024 KB
cpu MHz		: 2550.000
`)
	writeMonitorFixture(t, filepath.Join(proc, "sys", "kernel", "osrelease"), "6.12-test\n")
	writeMonitorFixture(t, filepath.Join(proc, "mounts"),
		"overlay / overlay rw 0 0\n"+
			"/dev/testdata "+filepath.ToSlash(root)+" xfs rw 0 0\n")
	writeMonitorFixture(t, filepath.Join(root, "etc", "os-release"), "PRETTY_NAME=\"Test Linux 13\"\n")
	for _, id := range []string{"cpu0", "cpu1"} {
		dir := filepath.Join(sys, "devices", "system", "cpu", id, "cpufreq")
		freq := "2400000"
		if id == "cpu1" {
			freq = "2600000"
		}
		writeMonitorFixture(t, filepath.Join(dir, "scaling_governor"), "powersave\n")
		writeMonitorFixture(t, filepath.Join(dir, "scaling_available_governors"), "performance powersave schedutil\n")
		writeMonitorFixture(t, filepath.Join(dir, "scaling_cur_freq"), freq+"\n")
		writeMonitorFixture(t, filepath.Join(dir, "scaling_driver"), "acpi-cpufreq\n")
		writeMonitorFixture(t, filepath.Join(dir, "scaling_min_freq"), "800000\n")
		writeMonitorFixture(t, filepath.Join(dir, "scaling_max_freq"), "4000000\n")
	}
	writeMonitorFixture(t, filepath.Join(sys, "class", "thermal", "thermal_zone0", "type"), "x86_pkg_temp\n")
	writeMonitorFixture(t, filepath.Join(sys, "class", "thermal", "thermal_zone0", "temp"), "45000\n")
	writeMonitorFixture(t, filepath.Join(sys, "class", "net", "eth0", "operstate"), "up\n")
	writeMonitorFixture(t, filepath.Join(sys, "class", "net", "eth0", "address"), "52:54:00:12:34:56\n")
	writeMonitorFixture(t, filepath.Join(sys, "class", "net", "eth0", "speed"), "1000\n")
}

func monitorItoa(n int) string {
	if n == 0 {
		return "0"
	}
	var b [20]byte
	i := len(b)
	for n > 0 {
		i--
		b[i] = byte('0' + n%10)
		n /= 10
	}
	return string(b[i:])
}

func monitorTestConfig(root string) config.Config {
	return config.Config{
		Listen:               "127.0.0.1:8080",
		DataDir:              root,
		FileRoot:             root,
		Bridge:               "va-br0",
		BridgeCIDR:           "192.168.200.1/24",
		AccelMode:            "tcg",
		MonitorEnabled:       true,
		MonitorInterval:      5 * time.Second,
		MonitorRetentionDays: 7,
		ProcRoot:             filepath.Join(root, "proc"),
		SysRoot:              filepath.Join(root, "sys"),
		StatusSyncEvery:      2 * time.Second,
	}
}

func TestMonitorCollectSQLiteAndCPUPolicy(t *testing.T) {
	root := t.TempDir()
	setupMonitorFixture(t, root, 1)
	cfg := monitorTestConfig(root)
	app := &App{Cfg: cfg, StartTime: time.Now(), Version: "test-version"}
	m, err := NewMonitorService(app)
	if err != nil {
		t.Fatalf("NewMonitorService: %v", err)
	}
	if _, err := os.Stat(cfg.MonitorDBPath()); err != nil {
		t.Fatalf("monitor SQLite database missing: %v", err)
	}
	first := m.Snapshot()
	if first.Settings.SQLiteVersion == "" {
		t.Fatal("expected SQLite version in settings")
	}
	if first.Settings.SampleCount < 1 || first.Settings.ConfigSnapshotCount < 1 {
		t.Fatalf("expected initial records, got %+v", first.Settings)
	}

	// Advance CPU/network counters and produce a second sample.
	time.Sleep(15 * time.Millisecond)
	setupMonitorFixture(t, root, 2)
	snap, err := m.SampleNow("test")
	if err != nil {
		t.Fatalf("SampleNow: %v", err)
	}
	if snap.CPU.UsagePercent < 20 || snap.CPU.UsagePercent > 40 {
		t.Fatalf("unexpected CPU usage: %+v", snap.CPU)
	}
	if len(snap.CPU.Cores) != 2 {
		t.Fatalf("expected 2 cores, got %+v", snap.CPU.Cores)
	}
	if snap.CPU.FrequencyMHz != 2500 {
		t.Fatalf("expected average frequency 2500 MHz, got %v", snap.CPU.FrequencyMHz)
	}
	if snap.Memory.TotalBytes != 8000000*1024 || snap.Memory.UsagePercent != 25 || snap.Memory.SwapUsagePercent != 25 {
		t.Fatalf("unexpected memory metrics: %+v", snap.Memory)
	}
	if len(snap.Network.Interfaces) != 1 || snap.Network.Interfaces[0].Name != "eth0" ||
		snap.Network.Interfaces[0].RXRateBytesPerSec <= 0 || snap.Network.Interfaces[0].TXRateBytesPerSec <= 0 {
		t.Fatalf("unexpected network metrics: %+v", snap.Network)
	}
	if snap.Network.TotalRXBytes != 3000 || snap.Network.TotalTXBytes != 1500 {
		t.Fatalf("unexpected network totals: %+v", snap.Network)
	}
	if len(snap.Disk.Filesystems) < 1 || snap.Disk.MaxUsagePercent <= 0 {
		t.Fatalf("unexpected disk metrics: %+v", snap.Disk)
	}
	if snap.Hardware.CPU.Model != "Test CPU Model" || snap.Hardware.CPU.LogicalCores != 2 ||
		snap.Hardware.CPU.Governor != "powersave" || len(snap.Hardware.CPU.AvailableGovernors) != 3 {
		t.Fatalf("unexpected CPU hardware info: %+v", snap.Hardware.CPU)
	}
	if len(snap.Temperatures) != 1 || snap.Temperatures[0].TempC != 45 || snap.Temperatures[0].Type != "x86_pkg_temp" {
		t.Fatalf("unexpected temperatures: %+v", snap.Temperatures)
	}
	if snap.OS.KernelVersion != "6.12-test" || snap.OS.PrettyName != "Test Linux 13" {
		t.Fatalf("unexpected OS info: %+v", snap.OS)
	}
	if !snap.CPUPolicy.Supported || snap.CPUPolicy.Governor != "powersave" || len(snap.CPUPolicy.CPUs) != 2 {
		t.Fatalf("unexpected CPU policy: %+v", snap.CPUPolicy)
	}
	if snap.Software.VirtAgentVersion != "test-version" || snap.Software.SQLiteVersion == "" || snap.Software.QEMUVersion == "" {
		t.Fatalf("unexpected software info: %+v", snap.Software)
	}
	if snap.Settings.SampleCount < 2 || snap.Settings.NetworkSampleCount < 1 || snap.Settings.DiskSampleCount < 1 {
		t.Fatalf("unexpected SQLite stats: %+v", snap.Settings)
	}
	cfgJSON, _ := json.Marshal(snap.Config)
	if strings.Contains(strings.ToLower(string(cfgJSON)), "password") || strings.Contains(strings.ToLower(string(cfgJSON)), "token") {
		t.Fatalf("config snapshot must not leak secrets: %s", cfgJSON)
	}

	hist, err := m.History("1h", 100)
	if err != nil {
		t.Fatalf("History: %v", err)
	}
	if len(hist.Points) < 1 {
		t.Fatalf("expected history points, got %+v", hist)
	}
	if _, err := m.History("invalid-window", 10); err == nil {
		t.Fatal("expected invalid history window error")
	}
	configs, err := m.ConfigHistory(10)
	if err != nil || len(configs) != 1 || configs[0].Reason != "startup" {
		t.Fatalf("unexpected config history after regular samples: %+v err=%v", configs, err)
	}

	// Governor change must update every CPU and record a config snapshot.
	pol, err := m.SetCPUGovernor("performance")
	if err != nil {
		t.Fatalf("SetCPUGovernor: %v", err)
	}
	if pol.Governor != "performance" {
		t.Fatalf("unexpected governor after set: %+v", pol)
	}
	for _, id := range []string{"cpu0", "cpu1"} {
		got := readTrimFile(filepath.Join(root, "sys", "devices", "system", "cpu", id, "cpufreq", "scaling_governor"))
		if got != "performance" {
			t.Fatalf("%s governor = %q", id, got)
		}
	}
	configs, err = m.ConfigHistory(10)
	if err != nil || len(configs) < 2 || configs[0].Reason != "cpu_policy" || configs[0].Config.CPUPolicy.Governor != "performance" {
		t.Fatalf("expected cpu_policy config snapshot: %+v err=%v", configs, err)
	}
	if _, err := m.SetCPUGovernor("bogus-governor"); !errors.Is(err, ErrMonitorInvalidGovernor) {
		t.Fatalf("expected invalid governor error, got %v", err)
	}
	if _, err := m.SetCPUGovernor("bad governor"); !errors.Is(err, ErrMonitorInvalidGovernor) {
		t.Fatalf("expected malformed governor rejection, got %v", err)
	}

	// Reopen the same SQLite database and confirm persistence.
	m.Close()
	m2, err := NewMonitorService(app)
	if err != nil {
		t.Fatalf("reopen monitor service: %v", err)
	}
	defer m2.Close()
	hist2, err := m2.History("1h", 100)
	if err != nil || len(hist2.Points) < 1 {
		t.Fatalf("expected persisted history after reopen: %+v err=%v", hist2, err)
	}
	if m2.Snapshot().Settings.SampleCount < 3 {
		t.Fatalf("expected persisted sample count after reopen, got %+v", m2.Snapshot().Settings)
	}
	configs2, err := m2.ConfigHistory(10)
	if err != nil || len(configs2) < 3 {
		t.Fatalf("expected persisted config history after reopen: %+v err=%v", configs2, err)
	}
}

func TestMonitorCPUGovernorUnsupported(t *testing.T) {
	root := t.TempDir()
	setupMonitorFixture(t, root, 1)
	// Remove cpufreq dirs to simulate a VM/container without CPU frequency control.
	if err := os.RemoveAll(filepath.Join(root, "sys", "devices", "system", "cpu")); err != nil {
		t.Fatal(err)
	}
	cfg := monitorTestConfig(root)
	app := &App{Cfg: cfg, StartTime: time.Now(), Version: "test"}
	m, err := NewMonitorService(app)
	if err != nil {
		t.Fatalf("NewMonitorService: %v", err)
	}
	defer m.Close()
	pol := m.CPUPolicy()
	if pol.Supported {
		t.Fatalf("expected unsupported CPU policy, got %+v", pol)
	}
	if _, err := m.SetCPUGovernor("performance"); !errors.Is(err, ErrMonitorUnsupported) {
		t.Fatalf("expected ErrMonitorUnsupported, got %v", err)
	}
	snap := m.Snapshot()
	if snap.CPUPolicy.Supported || snap.Hardware.CPU.Governor != "" {
		t.Fatalf("unexpected snapshot policy: %+v", snap.CPUPolicy)
	}
	var _ model.MonitorSnapshot = *snap
}
