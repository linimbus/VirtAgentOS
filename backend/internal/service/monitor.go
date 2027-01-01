package service

import (
	"bufio"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
	_ "modernc.org/sqlite"

	"virtagentos/internal/config"
	"virtagentos/internal/model"
)

var (
	// ErrMonitorUnsupported means the host does not expose writable cpufreq controls.
	ErrMonitorUnsupported = errors.New("当前系统不支持 CPU 调频/调度策略设置（未发现 cpufreq 接口）")
	// ErrMonitorInvalidGovernor means the requested governor is malformed or unavailable.
	ErrMonitorInvalidGovernor = errors.New("无效的 CPU 调度策略")
)

var (
	monitorCoreDirRe   = regexp.MustCompile(`^cpu([0-9]+)$`)
	monitorGovernorRe  = regexp.MustCompile(`^[a-z0-9][a-z0-9_]{0,31}$`)
	monitorDefaultPath = regexp.MustCompile(`^cpu[0-9]*$`)
)

type cpuCounters struct {
	user, nice, system, idle, iowait, irq, softirq, steal uint64
}

func (c cpuCounters) total() uint64 {
	return c.user + c.nice + c.system + c.idle + c.iowait + c.irq + c.softirq + c.steal
}

type netCounters struct {
	rxBytes, txBytes     uint64
	rxPackets, txPackets uint64
	rxErrors, txErrors   uint64
	rxDropped, txDropped uint64
}

type cpuInfoData struct {
	Model         string
	Vendor        string
	LogicalCores  int
	PhysicalCores int
	CacheKB       int
	Freqs         map[int]float64
	IDs           []int
}

// MonitorService samples host CPU/memory/network/disk metrics, records them in
// SQLite, serves live snapshots and manages CPU frequency governors.
type MonitorService struct {
	app *App
	cfg config.Config

	mu                    sync.Mutex
	db                    *sql.DB
	dbPath                string
	closed                bool
	latest                *model.MonitorSnapshot
	prevCPU               map[string]cpuCounters
	prevNet               map[string]netCounters
	prevNetAt             time.Time
	prevPruneAt           time.Time
	lastConfigFingerprint string
	lastSampleErr         string
	sqliteVersion         string
	qemuVersion           string
	lastHealthAt          time.Time
	cachedServices        []model.HealthService
	cachedLibvirt         string
}

func NewMonitorService(app *App) (*MonitorService, error) {
	if app == nil {
		return nil, errors.New("monitor service requires app")
	}
	cfg := app.Cfg
	if cfg.MonitorInterval <= 0 {
		cfg.MonitorInterval = 5 * time.Second
	}
	if cfg.MonitorRetentionDays <= 0 {
		cfg.MonitorRetentionDays = 7
	}
	if strings.TrimSpace(cfg.ProcRoot) == "" {
		cfg.ProcRoot = "/proc"
	}
	if strings.TrimSpace(cfg.SysRoot) == "" {
		cfg.SysRoot = "/sys"
	}
	dbPath := cfg.MonitorDBPath()
	if dbPath == "" {
		dbPath = filepath.Join(cfg.DataDir, "monitor.db")
	}
	if err := os.MkdirAll(filepath.Dir(dbPath), 0o755); err != nil {
		return nil, fmt.Errorf("创建监控数据库目录失败: %w", err)
	}
	db, err := openMonitorDB(dbPath)
	if err != nil {
		return nil, fmt.Errorf("打开监控 SQLite 数据库失败: %w", err)
	}
	m := &MonitorService{
		app:           app,
		cfg:           cfg,
		db:            db,
		dbPath:        dbPath,
		prevCPU:       map[string]cpuCounters{},
		prevNet:       map[string]netCounters{},
		sqliteVersion: querySQLiteVersion(db),
		qemuVersion:   detectQEMUVersion(),
	}
	if err := m.pruneLocked(time.Now()); err != nil && app.Logger != nil {
		app.Logger.Printf("WARN 清理监控历史失败: %v", err)
	}
	m.prevPruneAt = time.Now()
	if _, err := m.sampleLocked(time.Now(), "startup"); err != nil && app.Logger != nil {
		app.Logger.Printf("WARN 初始系统监控采样失败: %v", err)
	}
	return m, nil
}

// Run starts the periodic background sampler until ctx is cancelled.
func (m *MonitorService) Run(ctx context.Context) {
	if m == nil {
		return
	}
	interval := m.cfg.MonitorInterval
	if interval <= 0 {
		interval = 5 * time.Second
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if _, err := m.SampleNow("periodic"); err != nil && m.app != nil && m.app.Logger != nil {
				m.app.Logger.Printf("WARN 周期监控采样失败: %v", err)
			}
		}
	}
}

// Close flushes and closes the SQLite database.
func (m *MonitorService) Close() {
	if m == nil {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return
	}
	m.closed = true
	if m.db != nil {
		_ = m.db.Close()
		m.db = nil
	}
}

func cloneSnapshot(s *model.MonitorSnapshot) *model.MonitorSnapshot {
	if s == nil {
		return &model.MonitorSnapshot{}
	}
	c := *s
	return &c
}

// Snapshot returns the latest collected snapshot, sampling on demand if needed.
func (m *MonitorService) Snapshot() *model.MonitorSnapshot {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.latest == nil {
		if snap, err := m.sampleLocked(time.Now(), "live"); err == nil && snap != nil {
			return snap
		}
		return &model.MonitorSnapshot{
			Time:     time.Now().UTC(),
			Settings: m.buildSettingsLocked(),
		}
	}
	return cloneSnapshot(m.latest)
}

// SampleNow collects a new snapshot and records it in SQLite (manual/sample API).
func (m *MonitorService) SampleNow(reason string) (*model.MonitorSnapshot, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return nil, errors.New("监控服务已关闭")
	}
	if strings.TrimSpace(reason) == "" {
		reason = "manual"
	}
	snap, err := m.sampleLocked(time.Now(), reason)
	if snap == nil {
		snap = cloneSnapshot(m.latest)
	}
	return snap, err
}

// CPUPolicy returns the current cpufreq governor state from sysfs.
func (m *MonitorService) CPUPolicy() model.CPUPolicy {
	m.mu.Lock()
	defer m.mu.Unlock()
	policy, _ := readCPUPolicy(m.cfg.SysRoot, readCPUInfo(m.cfg.ProcRoot))
	return policy
}

// SetCPUGovernor validates and applies a governor to every CPU with cpufreq.
func (m *MonitorService) SetCPUGovernor(governor string) (*model.CPUPolicy, error) {
	governor = strings.TrimSpace(governor)
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return nil, errors.New("监控服务已关闭")
	}
	info := readCPUInfo(m.cfg.ProcRoot)
	policy, _ := readCPUPolicy(m.cfg.SysRoot, info)
	if !policy.Supported {
		return nil, ErrMonitorUnsupported
	}
	if governor == "" || !monitorGovernorRe.MatchString(governor) {
		return nil, fmt.Errorf("%w: %q", ErrMonitorInvalidGovernor, governor)
	}
	allowed := false
	for _, g := range policy.AvailableGovernors {
		if g == governor {
			allowed = true
			break
		}
	}
	if !allowed {
		return nil, fmt.Errorf("%w: %q（可用: %s）", ErrMonitorInvalidGovernor, governor, strings.Join(policy.AvailableGovernors, ", "))
	}
	base := filepath.Join(m.cfg.SysRoot, "devices", "system", "cpu")
	entries, err := os.ReadDir(base)
	if err != nil {
		return nil, fmt.Errorf("读取 CPU 列表失败: %w", err)
	}
	applied := 0
	for _, e := range entries {
		if !monitorCoreDirRe.MatchString(e.Name()) {
			continue
		}
		target := filepath.Join(base, e.Name(), "cpufreq", "scaling_governor")
		if _, statErr := os.Stat(target); statErr != nil {
			continue
		}
		if err := os.WriteFile(target, []byte(governor+"\n"), 0o644); err != nil {
			return nil, fmt.Errorf("写入 %s 失败: %w", target, err)
		}
		applied++
	}
	if applied == 0 {
		return nil, ErrMonitorUnsupported
	}
	if snap, sampleErr := m.sampleLocked(time.Now(), "cpu_policy"); sampleErr == nil && snap != nil {
		policy = snap.CPUPolicy
	} else {
		policy, _ = readCPUPolicy(m.cfg.SysRoot, info)
	}
	if m.app != nil && m.app.Events != nil {
		m.app.Events.Add("monitor.cpu_policy", "info", "system", "cpu", "设置 CPU 调度策略为 "+governor, "")
	}
	return &policy, nil
}

func (m *MonitorService) sampleLocked(now time.Time, reason string) (*model.MonitorSnapshot, error) {
	snap := m.collectLocked(now)
	if snap == nil {
		return nil, errors.New("采集系统监控数据失败")
	}
	var sampleErr error
	if m.cfg.MonitorEnabled && m.db != nil {
		if err := m.insertSampleLocked(snap); err != nil {
			sampleErr = err
			m.lastSampleErr = err.Error()
		} else {
			m.lastSampleErr = ""
		}
		cfgJSON, fingerprint, err := monitorConfigJSON(snap.Config)
		if err == nil && m.db != nil {
			insertReason := reason
			if m.lastConfigFingerprint == "" || fingerprint != m.lastConfigFingerprint || reason == "startup" || reason == "cpu_policy" {
				if insertReason != "startup" && insertReason != "cpu_policy" && insertReason != "config_changed" {
					insertReason = "config_changed"
				}
				if err := m.insertConfigSnapshotLocked(now, insertReason, fingerprint, cfgJSON); err != nil {
					if sampleErr == nil {
						sampleErr = err
					}
					m.lastSampleErr = err.Error()
				} else {
					m.lastConfigFingerprint = fingerprint
				}
			}
		}
		if m.prevPruneAt.IsZero() || now.Sub(m.prevPruneAt) >= 5*time.Minute {
			if err := m.pruneLocked(now); err != nil && m.app != nil && m.app.Logger != nil {
				m.app.Logger.Printf("WARN 清理监控历史失败: %v", err)
			}
			m.prevPruneAt = now
		}
	}
	snap.Settings = m.buildSettingsLocked()
	m.latest = snap
	return cloneSnapshot(snap), sampleErr
}

func (m *MonitorService) collectLocked(now time.Time) *model.MonitorSnapshot {
	procRoot := m.cfg.ProcRoot
	sysRoot := m.cfg.SysRoot
	info := readCPUInfo(procRoot)
	policy, sysFreqs := readCPUPolicy(sysRoot, info)
	statMap, _ := parseCPUStat(procRoot)

	cpu := model.CPUMetrics{
		Load1: 0, Load5: 0, Load15: 0,
		LogicalCores: info.LogicalCores,
		Cores:        []model.CPUCoreMetrics{},
	}
	if cpu.LogicalCores <= 0 {
		cpu.LogicalCores = runtime.NumCPU()
	}
	if cur, ok := statMap["cpu"]; ok {
		if prev, ok := m.prevCPU["cpu"]; ok {
			cpu.UsagePercent, cpu.UserPercent, cpu.SystemPercent, cpu.IOWaitPercent, cpu.IdlePercent, cpu.StealPercent = calcCPUDelta(cur, prev)
		}
	}
	if l1, l5, l15, running, processes, err := readLoadAvg(procRoot); err == nil {
		cpu.Load1, cpu.Load5, cpu.Load15 = l1, l5, l15
		cpu.Running, cpu.Processes = running, processes
	}

	freqMap := map[int]float64{}
	for id, mhz := range info.Freqs {
		if mhz > 0 {
			freqMap[id] = mhz
		}
	}
	for id, mhz := range sysFreqs {
		if mhz > 0 {
			freqMap[id] = mhz
		}
	}
	coreIDs := make([]int, 0)
	seenCore := map[int]bool{}
	for key := range statMap {
		if key != "cpu" && strings.HasPrefix(key, "cpu") {
			if id, err := strconv.Atoi(strings.TrimPrefix(key, "cpu")); err == nil {
				coreIDs = append(coreIDs, id)
				seenCore[id] = true
			}
		}
	}
	for id := range freqMap {
		if !seenCore[id] {
			coreIDs = append(coreIDs, id)
			seenCore[id] = true
		}
	}
	for _, id := range info.IDs {
		if !seenCore[id] {
			coreIDs = append(coreIDs, id)
			seenCore[id] = true
		}
	}
	sort.Ints(coreIDs)
	for _, id := range coreIDs {
		cm := model.CPUCoreMetrics{ID: id, FrequencyMHz: round2(freqMap[id])}
		key := "cpu" + strconv.Itoa(id)
		if cur, ok := statMap[key]; ok {
			if prev, ok := m.prevCPU[key]; ok {
				cm.UsagePercent, _, _, _, _, _ = calcCPUDelta(cur, prev)
			}
		}
		cpu.Cores = append(cpu.Cores, cm)
	}
	freqValues := make([]float64, 0, len(freqMap))
	for _, f := range freqMap {
		if f > 0 {
			freqValues = append(freqValues, f)
		}
	}
	if len(freqValues) > 0 {
		minF, maxF, sum := freqValues[0], freqValues[0], 0.0
		for _, f := range freqValues {
			if f < minF {
				minF = f
			}
			if f > maxF {
				maxF = f
			}
			sum += f
		}
		cpu.FrequencyMHz = round2(sum / float64(len(freqValues)))
		cpu.MinFrequencyMHz = round2(minF)
		cpu.MaxFrequencyMHz = round2(maxF)
	}
	if len(coreIDs) > 0 {
		cpu.LogicalCores = len(coreIDs)
	}
	cpu.UsagePercent = round2(cpu.UsagePercent)
	cpu.UserPercent = round2(cpu.UserPercent)
	cpu.SystemPercent = round2(cpu.SystemPercent)
	cpu.IOWaitPercent = round2(cpu.IOWaitPercent)
	cpu.IdlePercent = round2(cpu.IdlePercent)
	cpu.StealPercent = round2(cpu.StealPercent)
	if len(statMap) > 0 {
		m.prevCPU = statMap
	}

	mem := readMemoryMetrics(procRoot)

	network, netMap := collectNetworkMetrics(procRoot, sysRoot, now, m.prevNet, m.prevNetAt)
	if len(netMap) > 0 {
		m.prevNet = netMap
	}
	m.prevNetAt = now

	disk := collectDiskMetrics(procRoot, m.cfg.DataDir, m.cfg.FileRootClean())
	thermal := readThermalMetrics(sysRoot)
	osInfo := readOSInfo(procRoot)
	software := m.collectSoftwareLocked(now)

	hardware := model.HardwareInfo{
		CPU: model.CPUHardwareInfo{
			Model:              info.Model,
			Vendor:             info.Vendor,
			Architecture:       archName(),
			LogicalCores:       cpu.LogicalCores,
			PhysicalCores:      info.PhysicalCores,
			CacheKB:            info.CacheKB,
			Driver:             policy.Driver,
			Governor:           policy.Governor,
			AvailableGovernors: append([]string{}, policy.AvailableGovernors...),
			MinFrequencyKHz:    policy.MinFrequencyKHz,
			MaxFrequencyKHz:    policy.MaxFrequencyKHz,
		},
		MemoryTotalBytes: mem.TotalBytes,
		Temperatures:     append([]model.ThermalZone{}, thermal...),
	}
	cfgHardware := hardware
	cfgHardware.Temperatures = []model.ThermalZone{}
	cfgOS := osInfo
	cfgOS.UptimeSeconds = 0
	cfgInfo := model.MonitorConfigInfo{
		System:    m.systemConfigLocked(),
		OS:        cfgOS,
		Hardware:  cfgHardware,
		Software:  software,
		CPUPolicy: policy,
	}
	return &model.MonitorSnapshot{
		Time:         now.UTC(),
		CPU:          cpu,
		Memory:       mem,
		Network:      network,
		Disk:         disk,
		OS:           osInfo,
		Temperatures: thermal,
		Hardware:     hardware,
		Software:     software,
		CPUPolicy:    policy,
		Settings:     m.baseSettingsLocked(),
		Config:       cfgInfo,
	}
}

func calcCPUDelta(cur, prev cpuCounters) (usage, user, system, iowait, idle, steal float64) {
	val := func(a, b uint64) float64 {
		if a < b {
			return 0
		}
		return float64(a - b)
	}
	dUser := val(cur.user, prev.user) + val(cur.nice, prev.nice)
	dSystem := val(cur.system, prev.system) + val(cur.irq, prev.irq) + val(cur.softirq, prev.softirq)
	dIdle := val(cur.idle, prev.idle)
	dIO := val(cur.iowait, prev.iowait)
	dSteal := val(cur.steal, prev.steal)
	total := dUser + dSystem + dIdle + dIO + dSteal
	if total <= 0 {
		return 0, 0, 0, 0, 0, 0
	}
	user = 100 * dUser / total
	system = 100 * dSystem / total
	iowait = 100 * dIO / total
	idle = 100 * dIdle / total
	steal = 100 * dSteal / total
	usage = 100 - idle - iowait
	if usage < 0 {
		usage = 0
	}
	if usage > 100 {
		usage = 100
	}
	return
}

func (m *MonitorService) collectSoftwareLocked(now time.Time) model.SoftwareInfo {
	sw := model.SoftwareInfo{
		VirtAgentVersion: model.Version,
		SQLiteVersion:    m.sqliteVersion,
		QEMUVersion:      m.qemuVersion,
		GoVersion:        runtime.Version(),
		Services:         []model.HealthService{},
	}
	if m.app != nil {
		if m.app.Version != "" {
			sw.VirtAgentVersion = m.app.Version
		}
		sw.Accel = m.app.accel()
		sw.KVM = sw.Accel == "kvm"
		if m.app.LV != nil && m.app.Net != nil && m.app.Images != nil && m.app.VMs != nil {
			if m.lastHealthAt.IsZero() || now.Sub(m.lastHealthAt) >= 30*time.Second {
				h := m.app.Health()
				m.cachedServices = append([]model.HealthService{}, h.Services...)
				m.cachedLibvirt = h.LibvirtVersion
				m.lastHealthAt = now
			}
		}
	}
	sw.LibvirtVersion = m.cachedLibvirt
	if m.cachedServices != nil {
		sw.Services = append([]model.HealthService{}, m.cachedServices...)
	}
	return sw
}

func (m *MonitorService) systemConfigLocked() model.MonitorSystemConfig {
	cfg := m.cfg
	version := model.Version
	if m.app != nil {
		cfg = m.app.Cfg
		if m.app.Version != "" {
			version = m.app.Version
		}
	}
	intervalSec := int(cfg.MonitorInterval.Seconds())
	if intervalSec <= 0 {
		intervalSec = 5
	}
	retention := cfg.MonitorRetentionDays
	if retention <= 0 {
		retention = 7
	}
	return model.MonitorSystemConfig{
		Listen:                 cfg.Listen,
		DataDir:                cfg.DataDir,
		FileRoot:               cfg.FileRootClean(),
		Bridge:                 cfg.Bridge,
		BridgeCIDR:             cfg.BridgeCIDR,
		LibvirtSocket:          cfg.LibvirtSocket,
		AccelMode:              cfg.AccelMode,
		VNCListen:              cfg.VNCListen,
		VNCShareListen:         cfg.VNCShareListen,
		StatusSyncSeconds:      int(cfg.StatusSyncEvery.Seconds()),
		UpdateRoot:             cfg.UpdateRootClean(),
		UpdateScript:           cfg.UpdateScript,
		MonitorEnabled:         cfg.MonitorEnabled,
		MonitorIntervalSeconds: intervalSec,
		MonitorRetentionDays:   retention,
		MonitorDatabase:        m.dbPath,
		Version:                version,
	}
}

func (m *MonitorService) baseSettingsLocked() model.MonitorSettings {
	intervalSec := int(m.cfg.MonitorInterval.Seconds())
	if intervalSec <= 0 {
		intervalSec = 5
	}
	retention := m.cfg.MonitorRetentionDays
	if retention <= 0 {
		retention = 7
	}
	return model.MonitorSettings{
		Enabled:         m.cfg.MonitorEnabled,
		IntervalSeconds: intervalSec,
		RetentionDays:   retention,
		DatabasePath:    m.dbPath,
		SQLiteVersion:   m.sqliteVersion,
		LastSampleError: m.lastSampleErr,
	}
}

func (m *MonitorService) buildSettingsLocked() model.MonitorSettings {
	s := m.baseSettingsLocked()
	if m.db != nil {
		m.fillDBSettingsLocked(&s)
	}
	return s
}

// ---------- /proc and /sys parsers ----------

func readTrimFile(path string) string {
	b, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(b))
}

func readUintFile(path string) (uint64, bool) {
	s := readTrimFile(path)
	if s == "" {
		return 0, false
	}
	n, err := strconv.ParseUint(s, 10, 64)
	if err != nil {
		return 0, false
	}
	return n, true
}

func readFloatFile(path string) (float64, bool) {
	s := readTrimFile(path)
	if s == "" {
		return 0, false
	}
	f, err := strconv.ParseFloat(s, 64)
	if err != nil || f < 0 {
		return 0, false
	}
	return f, true
}

func readCPUInfo(procRoot string) cpuInfoData {
	d := cpuInfoData{Freqs: map[int]float64{}}
	b, err := os.ReadFile(filepath.Join(procRoot, "cpuinfo"))
	if err != nil {
		d.LogicalCores = runtime.NumCPU()
		return d
	}
	curID := -1
	for _, raw := range strings.Split(string(b), "\n") {
		line := strings.TrimSpace(raw)
		if line == "" {
			continue
		}
		parts := strings.SplitN(line, ":", 2)
		if len(parts) != 2 {
			continue
		}
		key := strings.TrimSpace(parts[0])
		val := strings.TrimSpace(parts[1])
		switch key {
		case "processor":
			if id, err := strconv.Atoi(val); err == nil {
				curID = id
				d.IDs = append(d.IDs, id)
				d.LogicalCores++
			}
		case "model name":
			if d.Model == "" {
				d.Model = val
			}
		case "vendor_id":
			if d.Vendor == "" {
				d.Vendor = val
			}
		case "cpu cores":
			if d.PhysicalCores == 0 {
				if n, err := strconv.Atoi(val); err == nil {
					d.PhysicalCores = n
				}
			}
		case "cache size":
			if d.CacheKB == 0 {
				if kb := parseCacheKB(val); kb > 0 {
					d.CacheKB = kb
				}
			}
		case "cpu MHz":
			if curID >= 0 {
				if mhz, err := strconv.ParseFloat(strings.Fields(val)[0], 64); err == nil && mhz > 0 {
					d.Freqs[curID] = mhz
				}
			}
		}
	}
	if d.LogicalCores == 0 {
		d.LogicalCores = runtime.NumCPU()
	}
	if d.Model == "" {
		d.Model = "Unknown CPU"
	}
	return d
}

func parseCacheKB(s string) int {
	fields := strings.Fields(strings.ToUpper(strings.TrimSpace(s)))
	for i := 0; i+1 < len(fields); i++ {
		if fields[i+1] == "KB" {
			if n, err := strconv.Atoi(fields[i]); err == nil {
				return n
			}
		}
	}
	return 0
}

func parseCPUStat(procRoot string) (map[string]cpuCounters, error) {
	out := map[string]cpuCounters{}
	f, err := os.Open(filepath.Join(procRoot, "stat"))
	if err != nil {
		return out, err
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		fields := strings.Fields(sc.Text())
		if len(fields) < 5 || !monitorDefaultPath.MatchString(fields[0]) {
			continue
		}
		vals := make([]uint64, 8)
		for i := 1; i < len(fields) && i <= 8; i++ {
			v, _ := strconv.ParseUint(fields[i], 10, 64)
			vals[i-1] = v
		}
		out[fields[0]] = cpuCounters{
			user: vals[0], nice: vals[1], system: vals[2], idle: vals[3],
			iowait: vals[4], irq: vals[5], softirq: vals[6], steal: vals[7],
		}
	}
	if err := sc.Err(); err != nil {
		return out, err
	}
	return out, nil
}

func readLoadAvg(procRoot string) (l1, l5, l15 float64, running, processes int, err error) {
	b, err := os.ReadFile(filepath.Join(procRoot, "loadavg"))
	if err != nil {
		return 0, 0, 0, 0, 0, err
	}
	fields := strings.Fields(string(b))
	if len(fields) < 4 {
		return 0, 0, 0, 0, 0, errors.New("invalid loadavg")
	}
	l1, _ = strconv.ParseFloat(fields[0], 64)
	l5, _ = strconv.ParseFloat(fields[1], 64)
	l15, _ = strconv.ParseFloat(fields[2], 64)
	rp := strings.Split(fields[3], "/")
	if len(rp) == 2 {
		running, _ = strconv.Atoi(rp[0])
		processes, _ = strconv.Atoi(rp[1])
	}
	return l1, l5, l15, running, processes, nil
}

func readUptime(procRoot string) float64 {
	fields := strings.Fields(readTrimFile(filepath.Join(procRoot, "uptime")))
	if len(fields) == 0 {
		return 0
	}
	v, _ := strconv.ParseFloat(fields[0], 64)
	return v
}

func readMeminfo(procRoot string) map[string]uint64 {
	out := map[string]uint64{}
	f, err := os.Open(filepath.Join(procRoot, "meminfo"))
	if err != nil {
		return out
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := sc.Text()
		parts := strings.SplitN(line, ":", 2)
		if len(parts) != 2 {
			continue
		}
		key := strings.TrimSpace(parts[0])
		fields := strings.Fields(parts[1])
		if len(fields) == 0 {
			continue
		}
		v, err := strconv.ParseUint(fields[0], 10, 64)
		if err != nil {
			continue
		}
		if len(fields) > 1 && strings.EqualFold(fields[1], "kB") {
			v *= 1024
		}
		out[key] = v
	}
	return out
}

func readMemoryMetrics(procRoot string) model.MemoryMetrics {
	mi := readMeminfo(procRoot)
	m := model.MemoryMetrics{
		TotalBytes:     mi["MemTotal"],
		FreeBytes:      mi["MemFree"],
		BuffersBytes:   mi["Buffers"],
		CachedBytes:    mi["Cached"],
		SwapTotalBytes: mi["SwapTotal"],
		SwapFreeBytes:  mi["SwapFree"],
	}
	m.AvailableBytes = mi["MemAvailable"]
	if m.AvailableBytes == 0 {
		m.AvailableBytes = m.FreeBytes + m.BuffersBytes + m.CachedBytes
		if m.AvailableBytes > m.TotalBytes {
			m.AvailableBytes = m.TotalBytes
		}
	}
	if m.TotalBytes > 0 {
		if m.AvailableBytes > m.TotalBytes {
			m.AvailableBytes = m.TotalBytes
		}
		m.UsedBytes = m.TotalBytes - m.AvailableBytes
		m.UsagePercent = round2(100 * float64(m.UsedBytes) / float64(m.TotalBytes))
	}
	if m.SwapTotalBytes > 0 {
		if m.SwapFreeBytes > m.SwapTotalBytes {
			m.SwapFreeBytes = m.SwapTotalBytes
		}
		m.SwapUsedBytes = m.SwapTotalBytes - m.SwapFreeBytes
		m.SwapUsagePercent = round2(100 * float64(m.SwapUsedBytes) / float64(m.SwapTotalBytes))
	}
	return m
}

func parseNetDev(procRoot string) (map[string]netCounters, error) {
	out := map[string]netCounters{}
	f, err := os.Open(filepath.Join(procRoot, "net", "dev"))
	if err != nil {
		return out, err
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	lineNo := 0
	for sc.Scan() {
		lineNo++
		if lineNo <= 2 {
			continue
		}
		line := sc.Text()
		idx := strings.IndexByte(line, ':')
		if idx < 0 {
			continue
		}
		name := strings.TrimSpace(line[:idx])
		fields := strings.Fields(line[idx+1:])
		if name == "" || len(fields) < 12 {
			continue
		}
		vals := make([]uint64, 16)
		for i := 0; i < len(fields) && i < 16; i++ {
			vals[i], _ = strconv.ParseUint(fields[i], 10, 64)
		}
		out[name] = netCounters{
			rxBytes: vals[0], rxPackets: vals[1], rxErrors: vals[2], rxDropped: vals[3],
			txBytes: vals[8], txPackets: vals[9], txErrors: vals[10], txDropped: vals[11],
		}
	}
	if err := sc.Err(); err != nil {
		return out, err
	}
	return out, nil
}

func hostAddressMap() map[string][]string {
	out := map[string][]string{}
	ifaces, err := net.Interfaces()
	if err != nil {
		return out
	}
	for _, iface := range ifaces {
		addrs, err := iface.Addrs()
		if err != nil {
			continue
		}
		for _, a := range addrs {
			if ipnet, ok := a.(*net.IPNet); ok {
				out[iface.Name] = append(out[iface.Name], ipnet.String())
			} else if a != nil {
				out[iface.Name] = append(out[iface.Name], a.String())
			}
		}
	}
	return out
}

func collectNetworkMetrics(procRoot, sysRoot string, now time.Time, prev map[string]netCounters, prevAt time.Time) (model.NetworkMetrics, map[string]netCounters) {
	cur, _ := parseNetDev(procRoot)
	next := map[string]netCounters{}
	m := model.NetworkMetrics{Interfaces: []model.NetworkInterfaceMetrics{}}
	addrs := hostAddressMap()
	names := make([]string, 0, len(cur))
	for name := range cur {
		if name == "lo" {
			continue
		}
		names = append(names, name)
	}
	sort.Strings(names)
	dt := 0.0
	if !prevAt.IsZero() {
		if d := now.Sub(prevAt).Seconds(); d > 0 {
			dt = d
		}
	}
	for _, name := range names {
		c := cur[name]
		next[name] = c
		im := model.NetworkInterfaceMetrics{
			Name:      name,
			RXBytes:   c.rxBytes,
			TXBytes:   c.txBytes,
			RXPackets: c.rxPackets,
			TXPackets: c.txPackets,
			RXErrors:  c.rxErrors,
			TXErrors:  c.txErrors,
			RXDropped: c.rxDropped,
			TXDropped: c.txDropped,
			Addresses: append([]string{}, addrs[name]...),
		}
		netDir := filepath.Join(sysRoot, "class", "net", name)
		im.OperState = readTrimFile(filepath.Join(netDir, "operstate"))
		im.MAC = readTrimFile(filepath.Join(netDir, "address"))
		if speed, ok := readUintFile(filepath.Join(netDir, "speed")); ok && speed > 0 && speed < 10000000 {
			im.SpeedMbps = int(speed)
		}
		if dt > 0 {
			if p, ok := prev[name]; ok {
				if c.rxBytes >= p.rxBytes {
					im.RXRateBytesPerSec = round2(float64(c.rxBytes-p.rxBytes) / dt)
				}
				if c.txBytes >= p.txBytes {
					im.TXRateBytesPerSec = round2(float64(c.txBytes-p.txBytes) / dt)
				}
			}
		}
		m.TotalRXBytes += im.RXBytes
		m.TotalTXBytes += im.TXBytes
		m.RXRateBytesPerSec += im.RXRateBytesPerSec
		m.TXRateBytesPerSec += im.TXRateBytesPerSec
		m.Interfaces = append(m.Interfaces, im)
	}
	m.RXRateBytesPerSec = round2(m.RXRateBytesPerSec)
	m.TXRateBytesPerSec = round2(m.TXRateBytesPerSec)
	return m, next
}

func unescapeMountPath(s string) string {
	r := strings.NewReplacer(`\040`, " ", `\011`, "\t", `\012`, "\n", `\134`, `\`)
	return r.Replace(s)
}

func collectDiskMetrics(procRoot, dataDir, fileRoot string) model.DiskMetrics {
	dm := model.DiskMetrics{Filesystems: []model.DiskUsageMetrics{}}
	type cand struct {
		device, mountpoint, fstype string
		priority                   int
	}
	cands := []cand{}
	seenMP := map[string]bool{}
	f, err := os.Open(filepath.Join(procRoot, "mounts"))
	if err == nil {
		sc := bufio.NewScanner(f)
		for sc.Scan() {
			fields := strings.Fields(sc.Text())
			if len(fields) < 4 {
				continue
			}
			dev := unescapeMountPath(fields[0])
			mp := unescapeMountPath(fields[1])
			fs := unescapeMountPath(fields[2])
			opts := strings.Split(fields[3], ",")
			readOnly := false
			for _, o := range opts {
				if o == "ro" {
					readOnly = true
					break
				}
			}
			prio := 2
			if mp == "/" {
				prio = 0
			} else if mp == fileRoot || mp == dataDir {
				prio = 1
			}
			switch fs {
			case "ext2", "ext3", "ext4", "xfs", "btrfs", "vfat", "ntfs", "ntfs3", "f2fs", "zfs":
			case "overlay":
				// Debian live-boot uses an overlay root; keep it only for root/data.
				if prio == 2 {
					continue
				}
			default:
				continue
			}
			if seenMP[mp] {
				continue
			}
			// Skip auxiliary read-only system mounts (e.g. /usr/src headers in WSL)
			// from capacity reporting; root/data mounts are always retained.
			if readOnly && prio == 2 {
				continue
			}
			seenMP[mp] = true
			cands = append(cands, cand{dev, mp, fs, prio})
		}
		f.Close()
	}
	sort.SliceStable(cands, func(i, j int) bool {
		if cands[i].priority != cands[j].priority {
			return cands[i].priority < cands[j].priority
		}
		return cands[i].mountpoint < cands[j].mountpoint
	})
	usedDev := map[string]bool{}
	for _, c := range cands {
		if c.priority == 2 && usedDev[c.device] {
			continue
		}
		var st syscall.Statfs_t
		if err := syscall.Statfs(c.mountpoint, &st); err != nil || st.Blocks == 0 {
			continue
		}
		usedDev[c.device] = true
		total := st.Blocks * uint64(st.Bsize)
		avail := st.Bavail * uint64(st.Bsize)
		used := (st.Blocks - st.Bfree) * uint64(st.Bsize)
		pct := 0.0
		if total > 0 {
			pct = round2(100 * float64(used) / float64(total))
		}
		dm.Filesystems = append(dm.Filesystems, model.DiskUsageMetrics{
			Mountpoint: c.mountpoint, Device: c.device, FSType: c.fstype,
			TotalBytes: total, UsedBytes: used, AvailableBytes: avail, UsagePercent: pct,
		})
		if pct > dm.MaxUsagePercent {
			dm.MaxUsagePercent = pct
		}
	}
	return dm
}

func readCPUPolicy(sysRoot string, info cpuInfoData) (model.CPUPolicy, map[int]float64) {
	policy := model.CPUPolicy{AvailableGovernors: []string{}, CPUs: []model.CPUGovernorState{}}
	freqs := map[int]float64{}
	base := filepath.Join(sysRoot, "devices", "system", "cpu")
	entries, err := os.ReadDir(base)
	if err != nil {
		policy.Message = "未发现 cpufreq 接口或 CPU sysfs 不可读"
		for id, mhz := range info.Freqs {
			if mhz > 0 {
				freqs[id] = mhz
			}
		}
		return policy, freqs
	}
	type coreDir struct {
		id  int
		dir string
	}
	cores := []coreDir{}
	for _, e := range entries {
		m := monitorCoreDirRe.FindStringSubmatch(e.Name())
		if m == nil {
			continue
		}
		id, _ := strconv.Atoi(m[1])
		cores = append(cores, coreDir{id: id, dir: filepath.Join(base, e.Name(), "cpufreq")})
	}
	sort.Slice(cores, func(i, j int) bool { return cores[i].id < cores[j].id })
	first := true
	for _, c := range cores {
		fi, err := os.Stat(c.dir)
		if err != nil || !fi.IsDir() {
			continue
		}
		policy.Supported = true
		gov := readTrimFile(filepath.Join(c.dir, "scaling_governor"))
		policy.CPUs = append(policy.CPUs, model.CPUGovernorState{Core: c.id, Governor: gov})
		if policy.Governor == "" && gov != "" {
			policy.Governor = gov
		}
		if khz, ok := readUintFile(filepath.Join(c.dir, "scaling_cur_freq")); ok && khz > 0 {
			freqs[c.id] = float64(khz) / 1000.0
		} else if khz, ok := readUintFile(filepath.Join(c.dir, "cpuinfo_cur_freq")); ok && khz > 0 {
			freqs[c.id] = float64(khz) / 1000.0
		}
		if first {
			first = false
			if s := readTrimFile(filepath.Join(c.dir, "scaling_available_governors")); s != "" {
				for _, g := range strings.Fields(s) {
					policy.AvailableGovernors = append(policy.AvailableGovernors, g)
				}
				sort.Strings(policy.AvailableGovernors)
			}
			policy.Driver = readTrimFile(filepath.Join(c.dir, "scaling_driver"))
			policy.MinFrequencyKHz, _ = readUintFile(filepath.Join(c.dir, "scaling_min_freq"))
			policy.MaxFrequencyKHz, _ = readUintFile(filepath.Join(c.dir, "scaling_max_freq"))
		}
	}
	if !policy.Supported {
		policy.Message = "未发现 cpufreq 接口（当前环境可能为虚拟机/容器或未启用 CPU 调频驱动）"
	}
	for id, mhz := range info.Freqs {
		if _, ok := freqs[id]; !ok && mhz > 0 {
			freqs[id] = mhz
		}
	}
	return policy, freqs
}

func readThermalMetrics(sysRoot string) []model.ThermalZone {
	out := []model.ThermalZone{}
	entries, err := os.ReadDir(filepath.Join(sysRoot, "class", "thermal"))
	if err == nil {
		for _, e := range entries {
			name := e.Name()
			if !strings.HasPrefix(name, "thermal_zone") {
				continue
			}
			dir := filepath.Join(sysRoot, "class", "thermal", name)
			raw, ok := readUintFile(filepath.Join(dir, "temp"))
			if !ok {
				continue
			}
			typ := readTrimFile(filepath.Join(dir, "type"))
			if typ == "" {
				typ = name
			}
			tempC := float64(raw)
			if tempC > 200 {
				tempC = tempC / 1000.0
			}
			if tempC <= 0 || tempC > 200 {
				continue
			}
			out = append(out, model.ThermalZone{Name: name, Type: typ, TempC: round2(tempC)})
		}
	}
	if len(out) == 0 {
		if hwEntries, err := os.ReadDir(filepath.Join(sysRoot, "class", "hwmon")); err == nil {
			for _, hw := range hwEntries {
				if !strings.HasPrefix(hw.Name(), "hwmon") {
					continue
				}
				dir := filepath.Join(sysRoot, "class", "hwmon", hw.Name())
				label := readTrimFile(filepath.Join(dir, "name"))
				if label == "" {
					label = hw.Name()
				}
				sub, err := os.ReadDir(dir)
				if err != nil {
					continue
				}
				for _, e := range sub {
					if !strings.HasPrefix(e.Name(), "temp") || !strings.HasSuffix(e.Name(), "_input") {
						continue
					}
					raw, ok := readUintFile(filepath.Join(dir, e.Name()))
					if !ok || raw == 0 {
						continue
					}
					tempC := float64(raw) / 1000.0
					if tempC <= 0 || tempC > 200 {
						continue
					}
					out = append(out, model.ThermalZone{Name: hw.Name() + "/" + strings.TrimSuffix(e.Name(), "_input"), Type: label, TempC: round2(tempC)})
				}
			}
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

func readOSInfo(procRoot string) model.OSInfo {
	hostname, _ := os.Hostname()
	osInfo := model.OSInfo{
		Hostname:      hostname,
		PrettyName:    "Linux",
		KernelVersion: readTrimFile(filepath.Join(procRoot, "sys", "kernel", "osrelease")),
		Architecture:  archName(),
		UptimeSeconds: round2(readUptime(procRoot)),
	}
	releasePath := filepath.Join(filepath.Dir(filepath.Clean(procRoot)), "etc", "os-release")
	if _, err := os.Stat(releasePath); err != nil {
		releasePath = "/etc/os-release"
	}
	if b, err := os.ReadFile(releasePath); err == nil {
		for _, line := range strings.Split(string(b), "\n") {
			if strings.HasPrefix(line, "PRETTY_NAME=") {
				osInfo.PrettyName = strings.Trim(strings.TrimPrefix(line, "PRETTY_NAME="), `"' `)
				break
			}
		}
	}
	if osInfo.KernelVersion == "" {
		var uts unix.Utsname
		if err := unix.Uname(&uts); err == nil {
			osInfo.KernelVersion = utsChars(uts.Release[:])
		}
	}
	return osInfo
}

func utsChars(arr []byte) string {
	b := make([]byte, 0, len(arr))
	for _, c := range arr {
		if c == 0 {
			break
		}
		b = append(b, c)
	}
	return string(b)
}

func archName() string {
	switch runtime.GOARCH {
	case "amd64":
		return "x86_64"
	case "arm64":
		return "aarch64"
	case "386":
		return "x86"
	default:
		return runtime.GOARCH
	}
}

func detectQEMUVersion() string {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "qemu-system-x86_64", "--version").Output()
	if err != nil {
		return ""
	}
	line := strings.TrimSpace(strings.Split(string(out), "\n")[0])
	return line
}

func round2(v float64) float64 {
	if v == 0 || v != v {
		return 0
	}
	return float64(int64(v*100+0.5)) / 100
}

// monitorConfigJSON marshals the configuration snapshot and returns its SHA-256
// fingerprint. Recorded configuration never contains passwords or tokens.
func monitorConfigJSON(cfg model.MonitorConfigInfo) ([]byte, string, error) {
	b, err := json.Marshal(cfg)
	if err != nil {
		return nil, "", err
	}
	return b, sha256HexBytes(b), nil
}
