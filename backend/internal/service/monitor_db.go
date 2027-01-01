package service

import (
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"virtagentos/internal/model"
)

const monitorSchemaSQL = `
CREATE TABLE IF NOT EXISTS metric_samples (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    ts INTEGER NOT NULL,
    cpu_percent REAL NOT NULL DEFAULT 0,
    cpu_freq_mhz REAL NOT NULL DEFAULT 0,
    cpu_user_percent REAL NOT NULL DEFAULT 0,
    cpu_system_percent REAL NOT NULL DEFAULT 0,
    cpu_iowait_percent REAL NOT NULL DEFAULT 0,
    cpu_idle_percent REAL NOT NULL DEFAULT 0,
    cpu_steal_percent REAL NOT NULL DEFAULT 0,
    load1 REAL NOT NULL DEFAULT 0,
    load5 REAL NOT NULL DEFAULT 0,
    load15 REAL NOT NULL DEFAULT 0,
    mem_total_bytes INTEGER NOT NULL DEFAULT 0,
    mem_used_bytes INTEGER NOT NULL DEFAULT 0,
    mem_available_bytes INTEGER NOT NULL DEFAULT 0,
    mem_percent REAL NOT NULL DEFAULT 0,
    swap_total_bytes INTEGER NOT NULL DEFAULT 0,
    swap_used_bytes INTEGER NOT NULL DEFAULT 0,
    swap_percent REAL NOT NULL DEFAULT 0,
    net_rx_bytes INTEGER NOT NULL DEFAULT 0,
    net_tx_bytes INTEGER NOT NULL DEFAULT 0,
    net_rx_rate REAL NOT NULL DEFAULT 0,
    net_tx_rate REAL NOT NULL DEFAULT 0,
    disk_total_bytes INTEGER NOT NULL DEFAULT 0,
    disk_used_bytes INTEGER NOT NULL DEFAULT 0,
    disk_available_bytes INTEGER NOT NULL DEFAULT 0,
    disk_percent REAL NOT NULL DEFAULT 0,
    uptime_seconds REAL NOT NULL DEFAULT 0,
    cpu_cores_json TEXT NOT NULL DEFAULT '[]',
    temperatures_json TEXT NOT NULL DEFAULT '[]'
);
CREATE INDEX IF NOT EXISTS idx_metric_samples_ts ON metric_samples(ts);

CREATE TABLE IF NOT EXISTS nic_samples (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    sample_id INTEGER NOT NULL REFERENCES metric_samples(id) ON DELETE CASCADE,
    ts INTEGER NOT NULL,
    name TEXT NOT NULL,
    oper_state TEXT NOT NULL DEFAULT '',
    mac TEXT NOT NULL DEFAULT '',
    speed_mbps INTEGER NOT NULL DEFAULT 0,
    addresses_json TEXT NOT NULL DEFAULT '[]',
    rx_bytes INTEGER NOT NULL DEFAULT 0,
    tx_bytes INTEGER NOT NULL DEFAULT 0,
    rx_rate REAL NOT NULL DEFAULT 0,
    tx_rate REAL NOT NULL DEFAULT 0,
    rx_packets INTEGER NOT NULL DEFAULT 0,
    tx_packets INTEGER NOT NULL DEFAULT 0,
    rx_errors INTEGER NOT NULL DEFAULT 0,
    tx_errors INTEGER NOT NULL DEFAULT 0,
    rx_dropped INTEGER NOT NULL DEFAULT 0,
    tx_dropped INTEGER NOT NULL DEFAULT 0
);
CREATE INDEX IF NOT EXISTS idx_nic_samples_sample ON nic_samples(sample_id);
CREATE INDEX IF NOT EXISTS idx_nic_samples_ts ON nic_samples(ts);

CREATE TABLE IF NOT EXISTS disk_samples (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    sample_id INTEGER NOT NULL REFERENCES metric_samples(id) ON DELETE CASCADE,
    ts INTEGER NOT NULL,
    mountpoint TEXT NOT NULL,
    device TEXT NOT NULL DEFAULT '',
    fs_type TEXT NOT NULL DEFAULT '',
    total_bytes INTEGER NOT NULL DEFAULT 0,
    used_bytes INTEGER NOT NULL DEFAULT 0,
    available_bytes INTEGER NOT NULL DEFAULT 0,
    usage_percent REAL NOT NULL DEFAULT 0
);
CREATE INDEX IF NOT EXISTS idx_disk_samples_sample ON disk_samples(sample_id);
CREATE INDEX IF NOT EXISTS idx_disk_samples_ts ON disk_samples(ts);

CREATE TABLE IF NOT EXISTS config_snapshots (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    ts INTEGER NOT NULL,
    reason TEXT NOT NULL,
    fingerprint TEXT NOT NULL,
    config_json TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_config_snapshots_ts ON config_snapshots(ts);
`

func openMonitorDB(path string) (*sql.DB, error) {
	u := &url.URL{Scheme: "file", Path: filepath.ToSlash(path)}
	dsn := u.String() + "?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)&_pragma=synchronous(NORMAL)&_pragma=foreign_keys(1)"
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	if err := db.Ping(); err != nil {
		_ = db.Close()
		return nil, err
	}
	if _, err := db.Exec(monitorSchemaSQL); err != nil {
		_ = db.Close()
		return nil, err
	}
	return db, nil
}

func querySQLiteVersion(db *sql.DB) string {
	if db == nil {
		return ""
	}
	var v string
	if err := db.QueryRow("SELECT sqlite_version()").Scan(&v); err != nil {
		return ""
	}
	return v
}

func sha256HexBytes(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

func (m *MonitorService) insertSampleLocked(snap *model.MonitorSnapshot) error {
	if m.db == nil || snap == nil {
		return errors.New("监控数据库不可用")
	}
	ts := snap.Time.UnixMilli()
	coresJSON, _ := json.Marshal(snap.CPU.Cores)
	if len(coresJSON) == 0 {
		coresJSON = []byte("[]")
	}
	tempsJSON, _ := json.Marshal(snap.Temperatures)
	if len(tempsJSON) == 0 {
		tempsJSON = []byte("[]")
	}
	var primary *model.DiskUsageMetrics
	for i := range snap.Disk.Filesystems {
		if snap.Disk.Filesystems[i].Mountpoint == "/" {
			primary = &snap.Disk.Filesystems[i]
			break
		}
	}
	if primary == nil && len(snap.Disk.Filesystems) > 0 {
		primary = &snap.Disk.Filesystems[0]
	}
	var diskTotal, diskUsed, diskAvail uint64
	if primary != nil {
		diskTotal, diskUsed, diskAvail = primary.TotalBytes, primary.UsedBytes, primary.AvailableBytes
	}
	tx, err := m.db.Begin()
	if err != nil {
		return err
	}
	res, err := tx.Exec(`INSERT INTO metric_samples (
		ts, cpu_percent, cpu_freq_mhz, cpu_user_percent, cpu_system_percent, cpu_iowait_percent, cpu_idle_percent, cpu_steal_percent,
		load1, load5, load15,
		mem_total_bytes, mem_used_bytes, mem_available_bytes, mem_percent, swap_total_bytes, swap_used_bytes, swap_percent,
		net_rx_bytes, net_tx_bytes, net_rx_rate, net_tx_rate,
		disk_total_bytes, disk_used_bytes, disk_available_bytes, disk_percent,
		uptime_seconds, cpu_cores_json, temperatures_json
	) VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		ts, snap.CPU.UsagePercent, snap.CPU.FrequencyMHz, snap.CPU.UserPercent, snap.CPU.SystemPercent,
		snap.CPU.IOWaitPercent, snap.CPU.IdlePercent, snap.CPU.StealPercent,
		snap.CPU.Load1, snap.CPU.Load5, snap.CPU.Load15,
		int64(snap.Memory.TotalBytes), int64(snap.Memory.UsedBytes), int64(snap.Memory.AvailableBytes), snap.Memory.UsagePercent,
		int64(snap.Memory.SwapTotalBytes), int64(snap.Memory.SwapUsedBytes), snap.Memory.SwapUsagePercent,
		int64(snap.Network.TotalRXBytes), int64(snap.Network.TotalTXBytes), snap.Network.RXRateBytesPerSec, snap.Network.TXRateBytesPerSec,
		int64(diskTotal), int64(diskUsed), int64(diskAvail), snap.Disk.MaxUsagePercent,
		snap.OS.UptimeSeconds, string(coresJSON), string(tempsJSON))
	if err != nil {
		_ = tx.Rollback()
		return err
	}
	sampleID, err := res.LastInsertId()
	if err != nil {
		_ = tx.Rollback()
		return err
	}
	for _, nic := range snap.Network.Interfaces {
		addrJSON, _ := json.Marshal(nic.Addresses)
		if len(addrJSON) == 0 {
			addrJSON = []byte("[]")
		}
		if _, err := tx.Exec(`INSERT INTO nic_samples (
			sample_id, ts, name, oper_state, mac, speed_mbps, addresses_json,
			rx_bytes, tx_bytes, rx_rate, tx_rate, rx_packets, tx_packets, rx_errors, tx_errors, rx_dropped, tx_dropped
		) VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
			sampleID, ts, nic.Name, nic.OperState, nic.MAC, nic.SpeedMbps, string(addrJSON),
			int64(nic.RXBytes), int64(nic.TXBytes), nic.RXRateBytesPerSec, nic.TXRateBytesPerSec,
			int64(nic.RXPackets), int64(nic.TXPackets), int64(nic.RXErrors), int64(nic.TXErrors),
			int64(nic.RXDropped), int64(nic.TXDropped)); err != nil {
			_ = tx.Rollback()
			return err
		}
	}
	for _, fs := range snap.Disk.Filesystems {
		if _, err := tx.Exec(`INSERT INTO disk_samples (
			sample_id, ts, mountpoint, device, fs_type, total_bytes, used_bytes, available_bytes, usage_percent
		) VALUES (?,?,?,?,?,?,?,?,?)`,
			sampleID, ts, fs.Mountpoint, fs.Device, fs.FSType,
			int64(fs.TotalBytes), int64(fs.UsedBytes), int64(fs.AvailableBytes), fs.UsagePercent); err != nil {
			_ = tx.Rollback()
			return err
		}
	}
	return tx.Commit()
}

func (m *MonitorService) insertConfigSnapshotLocked(now time.Time, reason, fingerprint string, cfgJSON []byte) error {
	if m.db == nil {
		return errors.New("监控数据库不可用")
	}
	_, err := m.db.Exec(`INSERT INTO config_snapshots (ts, reason, fingerprint, config_json) VALUES (?,?,?,?)`,
		now.UnixMilli(), reason, fingerprint, string(cfgJSON))
	return err
}

func (m *MonitorService) pruneLocked(now time.Time) error {
	if m.db == nil {
		return nil
	}
	retention := m.cfg.MonitorRetentionDays
	if retention < 1 {
		retention = 7
	}
	cutoff := now.Add(-time.Duration(retention) * 24 * time.Hour).UnixMilli()
	if _, err := m.db.Exec(`DELETE FROM metric_samples WHERE ts < ?`, cutoff); err != nil {
		return err
	}
	if _, err := m.db.Exec(`DELETE FROM config_snapshots WHERE ts < ?`, cutoff); err != nil {
		return err
	}
	if _, err := m.db.Exec(`DELETE FROM config_snapshots WHERE id NOT IN (SELECT id FROM config_snapshots ORDER BY ts DESC, id DESC LIMIT 200)`); err != nil {
		return err
	}
	_, _ = m.db.Exec(`PRAGMA wal_checkpoint(TRUNCATE)`)
	return nil
}

func (m *MonitorService) fillDBSettingsLocked(s *model.MonitorSettings) {
	if m.db == nil || s == nil {
		return
	}
	var samples, nics, disks, configs int64
	var minTS, maxTS sql.NullInt64
	_ = m.db.QueryRow(`SELECT COUNT(*), MIN(ts), MAX(ts) FROM metric_samples`).Scan(&samples, &minTS, &maxTS)
	_ = m.db.QueryRow(`SELECT COUNT(*) FROM nic_samples`).Scan(&nics)
	_ = m.db.QueryRow(`SELECT COUNT(*) FROM disk_samples`).Scan(&disks)
	_ = m.db.QueryRow(`SELECT COUNT(*) FROM config_snapshots`).Scan(&configs)
	s.SampleCount = samples
	s.NetworkSampleCount = nics
	s.DiskSampleCount = disks
	s.ConfigSnapshotCount = configs
	if minTS.Valid {
		t := time.UnixMilli(minTS.Int64).UTC()
		s.OldestSampleAt = &t
	}
	if maxTS.Valid {
		t := time.UnixMilli(maxTS.Int64).UTC()
		s.LatestSampleAt = &t
	}
	s.DatabaseSizeBytes = monitorDBSize(m.dbPath)
	s.SQLiteVersion = m.sqliteVersion
	s.LastSampleError = m.lastSampleErr
}

func monitorDBSize(path string) int64 {
	var total int64
	for _, p := range []string{path, path + "-wal", path + "-shm"} {
		if fi, err := os.Stat(p); err == nil {
			total += fi.Size()
		}
	}
	return total
}

func parseMonitorWindow(raw string) (string, time.Duration, error) {
	raw = strings.ToLower(strings.TrimSpace(raw))
	if raw == "" {
		raw = "1h"
	}
	var dur time.Duration
	if strings.HasSuffix(raw, "d") {
		n, err := strconv.Atoi(strings.TrimSuffix(raw, "d"))
		if err != nil || n <= 0 {
			return "", 0, fmt.Errorf("无效监控历史时间范围: %s", raw)
		}
		dur = time.Duration(n) * 24 * time.Hour
	} else {
		d, err := time.ParseDuration(raw)
		if err != nil || d <= 0 {
			return "", 0, fmt.Errorf("无效监控历史时间范围: %s (示例: 15m, 1h, 24h, 7d)", raw)
		}
		dur = d
	}
	if dur < time.Second {
		dur = time.Second
	}
	if dur > 366*24*time.Hour {
		return "", 0, fmt.Errorf("监控历史时间范围过大: %s", raw)
	}
	return raw, dur, nil
}

// History returns downsampled metric samples within the requested time window.
func (m *MonitorService) History(windowStr string, limit int) (*model.MonitorHistory, error) {
	label, dur, err := parseMonitorWindow(windowStr)
	if err != nil {
		return nil, err
	}
	if limit <= 0 {
		limit = 240
	}
	if limit > 1000 {
		limit = 1000
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	now := time.Now().UTC()
	since := now.Add(-dur)
	out := &model.MonitorHistory{
		Window: label,
		Since:  since,
		Until:  now,
		Points: []model.MonitorHistoryPoint{},
	}
	if m.db == nil {
		return out, nil
	}
	bucketMs := (now.UnixMilli() - since.UnixMilli()) / int64(limit)
	if bucketMs < 1000 {
		bucketMs = 1000
	}
	out.BucketSeconds = int(bucketMs / 1000)
	rows, err := m.db.Query(`SELECT (ts / ?) * ? AS bucket,
		AVG(cpu_percent), AVG(cpu_freq_mhz), AVG(mem_percent), AVG(swap_percent), AVG(load1),
		AVG(net_rx_bytes), AVG(net_tx_bytes), AVG(net_rx_rate), AVG(net_tx_rate), AVG(disk_percent), AVG(uptime_seconds)
		FROM metric_samples WHERE ts >= ? GROUP BY bucket ORDER BY bucket ASC`,
		bucketMs, bucketMs, since.UnixMilli())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var bucket int64
		var p model.MonitorHistoryPoint
		var rxBytes, txBytes float64
		if err := rows.Scan(&bucket, &p.CPUPercent, &p.CPUFrequencyMHz, &p.MemoryPercent, &p.SwapPercent, &p.Load1,
			&rxBytes, &txBytes, &p.NetRXRate, &p.NetTXRate, &p.DiskPercent, &p.UptimeSeconds); err != nil {
			return nil, err
		}
		if rxBytes < 0 {
			rxBytes = 0
		}
		if txBytes < 0 {
			txBytes = 0
		}
		p.Time = time.UnixMilli(bucket).UTC()
		p.NetRXBytes = uint64(rxBytes)
		p.NetTXBytes = uint64(txBytes)
		out.Points = append(out.Points, p)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

// ConfigHistory returns the most recent recorded configuration snapshots.
func (m *MonitorService) ConfigHistory(limit int) ([]model.MonitorConfigSnapshot, error) {
	if limit <= 0 {
		limit = 20
	}
	if limit > 200 {
		limit = 200
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	out := []model.MonitorConfigSnapshot{}
	if m.db == nil {
		return out, nil
	}
	rows, err := m.db.Query(`SELECT id, ts, reason, fingerprint, config_json FROM config_snapshots ORDER BY ts DESC, id DESC LIMIT ?`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id, ts int64
		var reason, fingerprint, cfgJSON string
		if err := rows.Scan(&id, &ts, &reason, &fingerprint, &cfgJSON); err != nil {
			return nil, err
		}
		var cfg model.MonitorConfigInfo
		if err := json.Unmarshal([]byte(cfgJSON), &cfg); err != nil {
			continue
		}
		out = append(out, model.MonitorConfigSnapshot{
			ID: id, Time: time.UnixMilli(ts).UTC(), Reason: reason, Fingerprint: fingerprint, Config: cfg,
		})
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}
