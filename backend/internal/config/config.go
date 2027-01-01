package config

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

type Config struct {
	Listen               string
	DataDir              string
	FileRoot             string
	LibvirtSocket        string
	Bridge               string
	BridgeCIDR           string
	AdminUser            string
	AdminPassword        string
	AccelMode            string // auto | kvm | tcg
	VNCListen            string
	VNCShareListen       string
	VNCTLSCert           string
	VNCTLSKey            string
	UpdateRoot           string
	UpdateSource         string
	UpdateScript         string
	ScriptsDir           string
	QemuImg              string
	GenISOImage          string
	Virsh                string
	IP                   string
	PCISysfsRoot         string
	VFIODevice           string
	StatusSyncEvery      time.Duration
	MonitorEnabled       bool
	MonitorInterval      time.Duration
	MonitorRetentionDays int
	MonitorDBFile        string
	ProcRoot             string
	SysRoot              string
	DefaultDiskSizeGiB   int
	MaxVCPUs             int
	MaxMemoryMiB         int
	MaxDiskSizeGiB       int
}

func getenv(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}

func Load() Config {
	syncSec, _ := strconv.Atoi(getenv("VIRTAGENT_SYNC_SECONDS", "2"))
	if syncSec < 1 {
		syncSec = 2
	}
	monInterval, _ := strconv.Atoi(getenv("VIRTAGENT_MONITOR_INTERVAL", "5"))
	if monInterval < 1 {
		monInterval = 5
	}
	if monInterval > 3600 {
		monInterval = 3600
	}
	monRetention, _ := strconv.Atoi(getenv("VIRTAGENT_MONITOR_RETENTION_DAYS", "7"))
	if monRetention < 1 {
		monRetention = 7
	}
	if monRetention > 3650 {
		monRetention = 3650
	}
	monEnabled := true
	switch strings.ToLower(strings.TrimSpace(getenv("VIRTAGENT_MONITOR_ENABLED", "true"))) {
	case "0", "false", "no", "off":
		monEnabled = false
	}
	procRoot := strings.TrimSpace(getenv("VIRTAGENT_MONITOR_PROC", "/proc"))
	if procRoot == "" {
		procRoot = "/proc"
	}
	sysRoot := strings.TrimSpace(getenv("VIRTAGENT_MONITOR_SYS", "/sys"))
	if sysRoot == "" {
		sysRoot = "/sys"
	}
	return Config{
		Listen:               getenv("VIRTAGENT_LISTEN", "0.0.0.0:8080"),
		DataDir:              getenv("VIRTAGENT_DATA_DIR", "/var/lib/virtagentos"),
		FileRoot:             getenv("VIRTAGENT_FILE_ROOT", "/data"),
		LibvirtSocket:        getenv("VIRTAGENT_LIBVIRT_SOCKET", "/var/run/libvirt/libvirt-sock"),
		Bridge:               getenv("VIRTAGENT_BRIDGE", "va-br0"),
		BridgeCIDR:           getenv("VIRTAGENT_BRIDGE_CIDR", "192.168.200.1/24"),
		AdminUser:            getenv("VIRTAGENT_ADMIN_USER", "admin"),
		AdminPassword:        getenv("VIRTAGENT_ADMIN_PASSWORD", "virtagent123"),
		AccelMode:            getenv("VIRTAGENT_ACCEL", "auto"),
		VNCListen:            getenv("VIRTAGENT_VNC_LISTEN", "127.0.0.1"),
		VNCShareListen:       getenv("VIRTAGENT_VNC_SHARE_LISTEN", "0.0.0.0"),
		VNCTLSCert:           strings.TrimSpace(os.Getenv("VIRTAGENT_VNC_TLS_CERT")),
		VNCTLSKey:            strings.TrimSpace(os.Getenv("VIRTAGENT_VNC_TLS_KEY")),
		UpdateRoot:           getenv("VIRTAGENT_UPDATE_ROOT", "/"),
		UpdateSource:         strings.TrimSpace(os.Getenv("VIRTAGENT_UPDATE_SOURCE")),
		UpdateScript:         getenv("VIRTAGENT_UPDATE_SCRIPT", "/usr/libexec/virtagentos/virtagent-update"),
		ScriptsDir:           getenv("VIRTAGENT_SCRIPTS_DIR", "/usr/libexec/virtagentos"),
		QemuImg:              getenv("VIRTAGENT_QEMU_IMG", "qemu-img"),
		GenISOImage:          getenv("VIRTAGENT_GENISOIMAGE", "genisoimage"),
		Virsh:                getenv("VIRTAGENT_VIRSH", "virsh"),
		IP:                   getenv("VIRTAGENT_IP", "ip"),
		PCISysfsRoot:         getenv("VIRTAGENT_PCI_SYSFS", "/sys/bus/pci/devices"),
		VFIODevice:           getenv("VIRTAGENT_VFIO_DEVICE", "/dev/vfio/vfio"),
		StatusSyncEvery:      time.Duration(syncSec) * time.Second,
		MonitorEnabled:       monEnabled,
		MonitorInterval:      time.Duration(monInterval) * time.Second,
		MonitorRetentionDays: monRetention,
		MonitorDBFile:        strings.TrimSpace(os.Getenv("VIRTAGENT_MONITOR_DB")),
		ProcRoot:             procRoot,
		SysRoot:              sysRoot,
		DefaultDiskSizeGiB:   5,
		MaxVCPUs:             64,
		MaxMemoryMiB:         1048576,
		MaxDiskSizeGiB:       65536,
	}
}

// FileRootClean returns the absolute managed file root. The Web file manager is
// hard-scoped to this directory (default /data) and can never escape it.
func (c Config) FileRootClean() string {
	r := strings.TrimSpace(c.FileRoot)
	if r == "" {
		r = "/data"
	}
	r = filepath.Clean(r)
	if !filepath.IsAbs(r) || r == string(filepath.Separator) {
		return "/data"
	}
	return r
}

func (c Config) VMDir() string        { return filepath.Join(c.DataDir, "vms") }
func (c Config) DiskDir() string      { return filepath.Join(c.DataDir, "disks") }
func (c Config) ImageDir() string     { return filepath.Join(c.DataDir, "images") }
func (c Config) TaskDir() string      { return filepath.Join(c.DataDir, "tasks") }
func (c Config) TempDir() string      { return filepath.Join(c.DataDir, "tmp") }
func (c Config) TapMapDir() string    { return filepath.Join(c.DataDir, "tap-bridge") }
func (c Config) SerialDir() string    { return filepath.Join(c.DataDir, "serial") }
func (c Config) CloudInitDir() string { return filepath.Join(c.DataDir, "cloudinit") }
func (c Config) NVRAMDir() string     { return filepath.Join(c.DataDir, "nvram") }
func (c Config) AuditFile() string    { return filepath.Join(c.DataDir, "audit.jsonl") }
func (c Config) EventsFile() string   { return filepath.Join(c.DataDir, "events.jsonl") }
func (c Config) AuthFile() string     { return filepath.Join(c.DataDir, "auth.json") }
func (c Config) BridgesFile() string  { return filepath.Join(c.DataDir, "bridges.json") }
func (c Config) SecretsDir() string   { return filepath.Join(c.DataDir, "secrets") }
func (c Config) VNCTLSDir() string    { return filepath.Join(c.DataDir, "vnc-tls") }
func (c Config) UpdateDir() string    { return filepath.Join(c.DataDir, "updates") }
func (c Config) MonitorDBPath() string {
	if p := strings.TrimSpace(c.MonitorDBFile); p != "" {
		return filepath.Clean(p)
	}
	return filepath.Join(c.DataDir, "monitor.db")
}
func (c Config) ScheduleFile() string {
	return filepath.Join(c.DataDir, "schedules.json")
}
func (c Config) ScheduleRunDir() string {
	return filepath.Join(c.DataDir, "schedule-runs")
}
func (c Config) UpdateConfigFile() string {
	return filepath.Join(c.UpdateDir(), "config.json")
}
func (c Config) UpdateStateFile() string {
	return filepath.Join(c.UpdateDir(), "state.json")
}
func (c Config) UpdateBackupsDir() string {
	return filepath.Join(c.UpdateDir(), "backups")
}
func (c Config) UpdateRootClean() string {
	r := strings.TrimSpace(c.UpdateRoot)
	if r == "" || r == "/" {
		return "/"
	}
	return filepath.Clean(r)
}
func (c Config) VersionFile() string {
	r := c.UpdateRootClean()
	if r == "/" {
		return "/etc/virtagentos/version"
	}
	return filepath.Join(r, "etc", "virtagentos", "version")
}
func (c Config) VNCSecretFile(id string) string {
	return filepath.Join(c.SecretsDir(), "vnc-"+id)
}

func (c Config) EnsureDirs() error {
	for _, d := range []string{
		c.DataDir, c.FileRootClean(), c.VMDir(), c.DiskDir(), c.ImageDir(), c.TaskDir(),
		c.TempDir(), c.TapMapDir(), c.SerialDir(), c.CloudInitDir(), c.NVRAMDir(), c.VNCTLSDir(), c.UpdateDir(), c.UpdateBackupsDir(),
	} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			return err
		}
	}
	if err := os.MkdirAll(c.SecretsDir(), 0o700); err != nil {
		return err
	}
	return os.Chmod(c.SecretsDir(), 0o700)
}
