// Package model contains the persisted and API-facing data structures of VirtAgentOS.
package model

import (
	"encoding/json"
	"time"
)

// Version is the application version compiled into the binaries. It can be
// overridden at build time with -ldflags "-X virtagentos/internal/model.Version=x.y.z".
var Version = "0.1.0"

const (
	ProductName   = "VirtAgentOS"
	StageName     = "P0 - Minimal Viable Virtualization Base"
	StateStopped  = "stopped"
	StateRunning  = "running"
	StatePaused   = "paused"
	StateCrashed  = "crashed"
	StateShutdown = "shutting-down"
	StateFailed   = "failed"
	StateUnknown  = "unknown"

	VNCShareAuthNone     = "none"
	VNCShareAuthPassword = "password"
)

// VNCShareConfig is the persisted, per-VM external VNC listener configuration.
// The VNC password itself is stored separately (0600) and never serialized here.
type VNCShareConfig struct {
	Enabled     bool   `json:"enabled"`
	Port        int    `json:"port"`
	Auth        string `json:"auth"`
	TLS         bool   `json:"tls"`
	PasswordSet bool   `json:"passwordSet"`
}

// UpdateVNCShareRequest is the PUT payload for /vms/{id}/vnc-share. Password is
// write-only; omit it (or send an empty string) to keep the existing secret.
type UpdateVNCShareRequest struct {
	Enabled       bool   `json:"enabled"`
	Port          int    `json:"port"`
	Auth          string `json:"auth"`
	TLS           bool   `json:"tls"`
	Password      string `json:"password,omitempty"`
	ClearPassword bool   `json:"clearPassword,omitempty"`
}

// VMDisk describes one virtual disk attached to a VM.
type VMDisk struct {
	Path      string `json:"path,omitempty"`
	TargetDev string `json:"targetDev,omitempty"`
	SizeGiB   int    `json:"sizeGiB"`
	Format    string `json:"format,omitempty"`   // qcow2 (default) | raw
	Bus       string `json:"bus,omitempty"`      // virtio (default) | scsi | sata | ide | usb
	Cache     string `json:"cache,omitempty"`    // default | none | writeback | writethrough | unsafe | directsync
	IO        string `json:"io,omitempty"`       // default | threads | native | io_uring
	Discard   string `json:"discard,omitempty"`  // ignore (default) | unmap
	Readonly  bool   `json:"readonly,omitempty"` // read-only disk
	ImageID   string `json:"imageId,omitempty"`
}

// VMNIC describes one virtual network interface attached to a VM.
type VMNIC struct {
	Network string `json:"network"`
	Model   string `json:"model,omitempty"` // virtio (default) | e1000 | e1000e | vmxnet3 | rtl8139
	MAC     string `json:"mac,omitempty"`
	TapName string `json:"tapName,omitempty"`
}

// CloudInitConfig is the API payload used to configure a NoCloud cloud-init seed.
// Password is write-only and is stored in a 0600 secret file, never in VM JSON.
type CloudInitConfig struct {
	Enabled  bool     `json:"enabled"`
	Hostname string   `json:"hostname,omitempty"`
	Username string   `json:"username,omitempty"`
	Password string   `json:"password,omitempty"`
	SSHKeys  []string `json:"sshKeys,omitempty"`
}

// VMCloudInit is the persisted cloud-init configuration of a VM.
type VMCloudInit struct {
	Enabled     bool     `json:"enabled"`
	Hostname    string   `json:"hostname,omitempty"`
	Username    string   `json:"username,omitempty"`
	PasswordSet bool     `json:"passwordSet"`
	SSHKeys     []string `json:"sshKeys,omitempty"`
	SeedPath    string   `json:"seedPath,omitempty"`
}

// USBDevice identifies a host USB device passed through by vendor/product ID.
type USBDevice struct {
	VendorID  string `json:"vendorId"`
	ProductID string `json:"productId"`
}

// VMSnapshot is snapshot metadata persisted alongside the VM configuration.
type VMSnapshot struct {
	Name        string    `json:"name"`
	Description string    `json:"description,omitempty"`
	CreatedAt   time.Time `json:"createdAt"`
	Current     bool      `json:"current,omitempty"`
}

// CreateSnapshotRequest is the POST payload for creating a VM snapshot.
type CreateSnapshotRequest struct {
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
}

// CloneVMRequest is the POST payload for cloning a VM (offline disk clone).
type CloneVMRequest struct {
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
}

// VM is the persisted configuration of a virtual machine. Runtime fields are
// populated on read and are never written back to the configuration file.
type VM struct {
	ID           string         `json:"id"`
	Name         string         `json:"name"`
	Description  string         `json:"description,omitempty"`
	VCPUs        int            `json:"vcpus"`
	MemoryMiB    int            `json:"memoryMiB"`
	MaxMemoryMiB int            `json:"maxMemoryMiB,omitempty"`
	DiskPath     string         `json:"diskPath"`
	DiskSizeGiB  int            `json:"diskSizeGiB"`
	ImageID      string         `json:"imageId,omitempty"`
	ISOPath      string         `json:"isoPath,omitempty"`
	ISOFirstBoot bool           `json:"isoFirstBoot,omitempty"`
	PCIDevices   []string       `json:"pciDevices,omitempty"`
	Network      string         `json:"network"`
	MAC          string         `json:"mac"`
	TapName      string         `json:"tapName"`
	VNCPort      int            `json:"vncPort,omitempty"`
	VNCListen    string         `json:"vncListen,omitempty"`
	VNCShare     VNCShareConfig `json:"vncShare"`
	State        string         `json:"state"`
	StateReason  string         `json:"stateReason,omitempty"`
	SerialLog    string         `json:"serialLog"`
	CreatedAt    time.Time      `json:"createdAt"`
	UpdatedAt    time.Time      `json:"updatedAt"`
	LastError    string         `json:"lastError,omitempty"`

	// Advanced configuration (P0/P1).
	Disks          []VMDisk     `json:"disks,omitempty"`
	NICs           []VMNIC      `json:"nics,omitempty"`
	Firmware       string       `json:"firmware,omitempty"` // bios (default) | uefi
	CPUModel       string       `json:"cpuModel,omitempty"`
	CPUMode        string       `json:"cpuMode,omitempty"`
	CPUSockets     int          `json:"cpuSockets,omitempty"`
	CPUCores       int          `json:"cpuCores,omitempty"`
	CPUThreads     int          `json:"cpuThreads,omitempty"`
	BootOrder      []string     `json:"bootOrder,omitempty"`
	BootMenu       bool         `json:"bootMenu,omitempty"`
	AutoStart      bool         `json:"autoStart,omitempty"`
	CloudInit      *VMCloudInit `json:"cloudInit,omitempty"`
	VNCStaticPort  int          `json:"vncStaticPort,omitempty"`
	VNCPasswordSet bool         `json:"vncPasswordSet"`
	VideoModel     string       `json:"videoModel,omitempty"`
	VideoMemoryKB  int          `json:"videoMemoryKB,omitempty"`
	VideoHeads     int          `json:"videoHeads,omitempty"`
	USBEnabled     bool         `json:"usbEnabled,omitempty"`
	InputTablet    bool         `json:"inputTablet,omitempty"`
	USBDevices     []USBDevice  `json:"usbDevices,omitempty"`
	Snapshots      []VMSnapshot `json:"snapshots,omitempty"`

	Runtime *VMRuntime `json:"runtime,omitempty"`
}

type VMRuntime struct {
	State        string `json:"state"`
	Reason       string `json:"reason,omitempty"`
	Active       bool   `json:"active"`
	CPUTimeNs    uint64 `json:"cpuTimeNs"`
	MemoryKiB    uint64 `json:"memoryKiB"`
	MaxMemoryKiB uint64 `json:"maxMemoryKiB"`
	NrVirtCPU    uint16 `json:"nrVirtCpu"`
	VNCPort      int    `json:"vncPort,omitempty"`
}

type CreateVMRequest struct {
	Name        string   `json:"name"`
	Description string   `json:"description"`
	VCPUs       int      `json:"vcpus"`
	MemoryMiB   int      `json:"memoryMiB"`
	DiskSizeGiB int      `json:"diskSizeGiB"`
	ImageID     string   `json:"imageId"`
	ISOPath     string   `json:"isoPath,omitempty"`
	Network     string   `json:"network"`
	PCIDevices  []string `json:"pciDevices,omitempty"`

	// Advanced configuration (P0/P1).
	Disks         []VMDisk         `json:"disks,omitempty"`
	NICs          []VMNIC          `json:"nics,omitempty"`
	Firmware      string           `json:"firmware,omitempty"`
	CPUModel      string           `json:"cpuModel,omitempty"`
	CPUMode       string           `json:"cpuMode,omitempty"`
	CPUSockets    int              `json:"cpuSockets,omitempty"`
	CPUCores      int              `json:"cpuCores,omitempty"`
	CPUThreads    int              `json:"cpuThreads,omitempty"`
	MaxMemoryMiB  int              `json:"maxMemoryMiB,omitempty"`
	BootOrder     []string         `json:"bootOrder,omitempty"`
	BootMenu      bool             `json:"bootMenu,omitempty"`
	AutoStart     bool             `json:"autoStart,omitempty"`
	CloudInit     *CloudInitConfig `json:"cloudInit,omitempty"`
	VNCListen     string           `json:"vncListen,omitempty"`
	VNCStaticPort int              `json:"vncStaticPort,omitempty"`
	VNCPassword   string           `json:"vncPassword,omitempty"`
	VideoModel    string           `json:"videoModel,omitempty"`
	VideoMemoryKB int              `json:"videoMemoryKB,omitempty"`
	VideoHeads    int              `json:"videoHeads,omitempty"`
	USBEnabled    bool             `json:"usbEnabled,omitempty"`
	InputTablet   bool             `json:"inputTablet,omitempty"`
	USBDevices    []USBDevice      `json:"usbDevices,omitempty"`
}

// UpdateVMRequest is the PATCH/PUT payload for editing a VM. Pointer fields make
// every setting optional; slices replace the corresponding list when present.
type UpdateVMRequest struct {
	Description            *string          `json:"description,omitempty"`
	VCPUs                  *int             `json:"vcpus,omitempty"`
	MemoryMiB              *int             `json:"memoryMiB,omitempty"`
	MaxMemoryMiB           *int             `json:"maxMemoryMiB,omitempty"`
	ISOPath                *string          `json:"isoPath,omitempty"`
	PCIDevices             *[]string        `json:"pciDevices,omitempty"`
	Disks                  *[]VMDisk        `json:"disks,omitempty"`
	NICs                   *[]VMNIC         `json:"nics,omitempty"`
	Firmware               *string          `json:"firmware,omitempty"`
	CPUModel               *string          `json:"cpuModel,omitempty"`
	CPUMode                *string          `json:"cpuMode,omitempty"`
	CPUSockets             *int             `json:"cpuSockets,omitempty"`
	CPUCores               *int             `json:"cpuCores,omitempty"`
	CPUThreads             *int             `json:"cpuThreads,omitempty"`
	BootOrder              *[]string        `json:"bootOrder,omitempty"`
	BootMenu               *bool            `json:"bootMenu,omitempty"`
	AutoStart              *bool            `json:"autoStart,omitempty"`
	CloudInit              *CloudInitConfig `json:"cloudInit,omitempty"`
	ClearCloudInitPassword bool             `json:"clearCloudInitPassword,omitempty"`
	VNCListen              *string          `json:"vncListen,omitempty"`
	VNCStaticPort          *int             `json:"vncStaticPort,omitempty"`
	VNCPassword            *string          `json:"vncPassword,omitempty"`
	ClearVNCPassword       bool             `json:"clearVncPassword,omitempty"`
	VideoModel             *string          `json:"videoModel,omitempty"`
	VideoMemoryKB          *int             `json:"videoMemoryKB,omitempty"`
	VideoHeads             *int             `json:"videoHeads,omitempty"`
	USBEnabled             *bool            `json:"usbEnabled,omitempty"`
	InputTablet            *bool            `json:"inputTablet,omitempty"`
	USBDevices             *[]USBDevice     `json:"usbDevices,omitempty"`
}

// PCIDevice describes a host PCI/PCIe function that can be passed through to a VM.
type PCIDevice struct {
	Address    string `json:"address"` // canonical domain:bus:slot.function (0000:01:00.0)
	Domain     string `json:"domain"`
	Bus        string `json:"bus"`
	Slot       string `json:"slot"`
	Function   string `json:"function"`
	ClassCode  string `json:"classCode"`
	ClassName  string `json:"className"`
	VendorID   string `json:"vendorId"`
	VendorName string `json:"vendorName,omitempty"`
	DeviceID   string `json:"deviceId"`
	Driver     string `json:"driver,omitempty"`
	IOMMUGroup int    `json:"iommuGroup,omitempty"`
	BootVGA    bool   `json:"bootVga,omitempty"`
}

// PCIInfo is the host PCI passthrough capability/device listing.
type PCIInfo struct {
	Devices       []PCIDevice `json:"devices"`
	IOMMUEnabled  bool        `json:"iommuEnabled"`
	VFIOAvailable bool        `json:"vfioAvailable"`
}

// DiskUsage describes filesystem space usage for a managed directory.
type DiskUsage struct {
	Path           string  `json:"path"`
	TotalBytes     uint64  `json:"totalBytes"`
	UsedBytes      uint64  `json:"usedBytes"`
	AvailableBytes uint64  `json:"availableBytes"`
	UsagePercent   float64 `json:"usagePercent"`
}

// FileEntry describes one file or directory under the managed /data file root.
type FileEntry struct {
	Name      string    `json:"name"`
	Path      string    `json:"path"`
	IsDir     bool      `json:"isDir"`
	IsSymlink bool      `json:"isSymlink,omitempty"`
	Size      int64     `json:"size"`
	ModTime   time.Time `json:"modTime"`
}

// FileListing is the API response for a managed directory listing.
type FileListing struct {
	Root      string      `json:"root"`
	Path      string      `json:"path"`
	Parent    string      `json:"parent"`
	Entries   []FileEntry `json:"entries"`
	DiskUsage *DiskUsage  `json:"diskUsage,omitempty"`
}

// ISOFile describes an ISO image discoverable under the managed file root.
type ISOFile struct {
	Name    string    `json:"name"`
	Path    string    `json:"path"`
	Size    int64     `json:"size"`
	ModTime time.Time `json:"modTime"`
}

// Image is a qcow2 base image stored on the host.
type Image struct {
	ID                string     `json:"id"`
	Name              string     `json:"name"`
	Format            string     `json:"format"`
	Path              string     `json:"path"`
	SizeBytes         int64      `json:"sizeBytes"`
	VirtualSizeBytes  int64      `json:"virtualSizeBytes"`
	SHA256            string     `json:"sha256"`
	Description       string     `json:"description,omitempty"`
	CreatedAt         time.Time  `json:"createdAt"`
	VerifiedAt        *time.Time `json:"verifiedAt,omitempty"`
	VerificationState string     `json:"verificationState,omitempty"`
	References        []ImageRef `json:"references,omitempty"`
}

type ImageRef struct {
	VMID   string `json:"vmId"`
	VMName string `json:"vmName"`
	State  string `json:"state"`
}

type ImageVerifyResult struct {
	ImageID      string    `json:"imageId"`
	OK           bool      `json:"ok"`
	ChecksumOK   bool      `json:"checksumOk"`
	QemuImgCheck string    `json:"qemuImgCheck"`
	Details      []string  `json:"details,omitempty"`
	CheckedAt    time.Time `json:"checkedAt"`
}

type NetworkInfo struct {
	Name      string   `json:"name"`
	State     string   `json:"state"`
	MAC       string   `json:"mac,omitempty"`
	Addresses []string `json:"addresses"`
	CIDR      string   `json:"cidr,omitempty"`
	Members   []string `json:"members"`
	Managed   bool     `json:"managed"`
}

type HostLink struct {
	Name      string   `json:"name"`
	Type      string   `json:"type"`
	State     string   `json:"state"`
	Master    string   `json:"master,omitempty"`
	MAC       string   `json:"mac,omitempty"`
	Addresses []string `json:"addresses,omitempty"`
}

type NetCheck struct {
	Name    string `json:"name"`
	OK      bool   `json:"ok"`
	Message string `json:"message"`
}

type NetworkStatus struct {
	Bridges    []NetworkInfo `json:"bridges"`
	Interfaces []HostLink    `json:"interfaces"`
	Checks     []NetCheck    `json:"checks,omitempty"`
}

type StorageUsage struct {
	Path           string  `json:"path"`
	TotalBytes     uint64  `json:"totalBytes"`
	UsedBytes      uint64  `json:"usedBytes"`
	AvailableBytes uint64  `json:"availableBytes"`
	UsagePercent   float64 `json:"usagePercent"`
	ImagesBytes    int64   `json:"imagesBytes"`
	DisksBytes     int64   `json:"disksBytes"`
	ImageCount     int     `json:"imageCount"`
	VMCount        int     `json:"vmCount"`
	RunningVMCount int     `json:"runningVmCount"`
}

type HealthService struct {
	Name    string `json:"name"`
	OK      bool   `json:"ok"`
	Message string `json:"message"`
}

type Health struct {
	Status         string          `json:"status"`
	Version        string          `json:"version"`
	Product        string          `json:"product"`
	Stage          string          `json:"stage"`
	Time           time.Time       `json:"time"`
	UptimeSeconds  int64           `json:"uptimeSeconds"`
	Hostname       string          `json:"hostname"`
	Accel          string          `json:"accel"`
	KVM            bool            `json:"kvm"`
	LibvirtVersion string          `json:"libvirtVersion,omitempty"`
	Bridge         string          `json:"bridge"`
	DataDir        string          `json:"dataDir"`
	Services       []HealthService `json:"services"`
	Storage        *StorageUsage   `json:"storage,omitempty"`
}

type TaskStep struct {
	Name    string    `json:"name"`
	Status  string    `json:"status"`
	Message string    `json:"message,omitempty"`
	Time    time.Time `json:"time"`
}

type Task struct {
	ID           string          `json:"id"`
	Type         string          `json:"type"`
	Status       string          `json:"status"`
	Progress     int             `json:"progress"`
	Message      string          `json:"message,omitempty"`
	Error        string          `json:"error,omitempty"`
	ResourceType string          `json:"resourceType,omitempty"`
	ResourceID   string          `json:"resourceId,omitempty"`
	ResourceName string          `json:"resourceName,omitempty"`
	Actor        string          `json:"actor,omitempty"`
	Params       json.RawMessage `json:"params,omitempty"`
	Result       json.RawMessage `json:"result,omitempty"`
	Steps        []TaskStep      `json:"steps,omitempty"`
	CreatedAt    time.Time       `json:"createdAt"`
	StartedAt    *time.Time      `json:"startedAt,omitempty"`
	FinishedAt   *time.Time      `json:"finishedAt,omitempty"`
}

const (
	TaskQueued    = "queued"
	TaskRunning   = "running"
	TaskSucceeded = "succeeded"
	TaskFailed    = "failed"
	TaskCancelled = "cancelled"
)

type Event struct {
	ID         string    `json:"id"`
	Type       string    `json:"type"`
	Level      string    `json:"level"`
	Resource   string    `json:"resource,omitempty"`
	ResourceID string    `json:"resourceId,omitempty"`
	Message    string    `json:"message"`
	Details    string    `json:"details,omitempty"`
	Time       time.Time `json:"time"`
}

type AuditRecord struct {
	ID         string    `json:"id"`
	Time       time.Time `json:"time"`
	Actor      string    `json:"actor"`
	Action     string    `json:"action"`
	Resource   string    `json:"resource,omitempty"`
	ResourceID string    `json:"resourceId,omitempty"`
	Params     any       `json:"params,omitempty"`
	Result     string    `json:"result"`
	Error      string    `json:"error,omitempty"`
	RemoteAddr string    `json:"remoteAddr,omitempty"`
}

type User struct {
	Username     string `json:"username"`
	PasswordHash string `json:"passwordHash,omitempty"`
	Password     string `json:"password,omitempty"`
	Role         string `json:"role"`
	Token        string `json:"token,omitempty"`
	ExpiresAt    string `json:"expiresAt,omitempty"`
}

type APIError struct {
	Code    string `json:"code"`
	Message string `json:"message"`
	Details any    `json:"details,omitempty"`
}

// ---------- online system update ----------

// UpdatePackage is one release package advertised by the update source index.
type UpdatePackage struct {
	Version    string `json:"version"`
	File       string `json:"file"`
	SHA256     string `json:"sha256"`
	Size       int64  `json:"size,omitempty"`
	ReleasedAt string `json:"releasedAt,omitempty"`
	Notes      string `json:"notes,omitempty"`
	Current    bool   `json:"current"`
	Installed  bool   `json:"installed"`
}

// UpdateIndex is the index.json document at the update source root.
type UpdateIndex struct {
	FormatVersion int             `json:"formatVersion"`
	Product       string          `json:"product"`
	Latest        string          `json:"latest,omitempty"`
	Versions      []UpdatePackage `json:"versions"`
}

// UpdateConfig is persisted in <dataDir>/updates/config.json.
type UpdateConfig struct {
	SourceURL  string `json:"sourceUrl"`
	AutoReboot bool   `json:"autoReboot"`
}

// UpdateOperation is one apply/rollback operation written by the update script
// to <dataDir>/updates/state.json (and recorded in history).
type UpdateOperation struct {
	ID              string `json:"id"`
	Action          string `json:"action"` // apply | rollback
	Status          string `json:"status"` // running | success | failed
	FromVersion     string `json:"fromVersion"`
	ToVersion       string `json:"toVersion"`
	Stage           string `json:"stage,omitempty"`
	Message         string `json:"message,omitempty"`
	Error           string `json:"error,omitempty"`
	SourceURL       string `json:"sourceUrl,omitempty"`
	Package         string `json:"package,omitempty"`
	BackupDir       string `json:"backupDir,omitempty"`
	RolledBack      bool   `json:"rolledBack"`
	RebootRequired  bool   `json:"rebootRequired"`
	RebootSimulated bool   `json:"rebootSimulated,omitempty"`
	RebootDelaySec  int    `json:"rebootDelaySeconds,omitempty"`
	BootCompleted   bool   `json:"bootCompleted,omitempty"`
	StartedAt       string `json:"startedAt,omitempty"`
	FinishedAt      string `json:"finishedAt,omitempty"`
}

// UpdateState is the on-disk state document managed by virtagent-update.
type UpdateState struct {
	Current *UpdateOperation  `json:"current"`
	History []UpdateOperation `json:"history"`
}

// UpdateBackup describes a local delta backup created before an update.
type UpdateBackup struct {
	ID          string `json:"id"`
	FromVersion string `json:"fromVersion"`
	ToVersion   string `json:"toVersion"`
	CreatedAt   string `json:"createdAt"`
	Action      string `json:"action,omitempty"`
	Existing    int    `json:"existingCount,omitempty"`
	Added       int    `json:"addedCount,omitempty"`
	Path        string `json:"path,omitempty"`
}

// UpdateStatus is the API/Web view of the update subsystem.
type UpdateStatus struct {
	RunningVersion   string            `json:"runningVersion"`
	InstalledVersion string            `json:"installedVersion"`
	SourceURL        string            `json:"sourceUrl"`
	AutoReboot       bool              `json:"autoReboot"`
	Busy             bool              `json:"busy"`
	UpdateRoot       string            `json:"updateRoot"`
	RebootRequired   bool              `json:"rebootRequired"`
	LastOperation    *UpdateOperation  `json:"lastOperation,omitempty"`
	History          []UpdateOperation `json:"history"`
	Backups          []UpdateBackup    `json:"backups"`
	Available        []UpdatePackage   `json:"available"`
	Latest           string            `json:"latest,omitempty"`
	IndexError       string            `json:"indexError,omitempty"`
	IndexCheckedAt   *time.Time        `json:"indexCheckedAt,omitempty"`
}

type UpdateConfigRequest struct {
	SourceURL  string `json:"sourceUrl"`
	AutoReboot *bool  `json:"autoReboot,omitempty"`
}

type UpdateApplyRequest struct {
	Version string `json:"version"`
}

type UpdateRollbackRequest struct {
	Version     string `json:"version"`
	LocalBackup bool   `json:"localBackup,omitempty"`
}

// ---------- system resource monitoring (SQLite time-series) ----------

type CPUCoreMetrics struct {
	ID           int     `json:"id"`
	UsagePercent float64 `json:"usagePercent"`
	FrequencyMHz float64 `json:"frequencyMhz,omitempty"`
}

type CPUMetrics struct {
	UsagePercent    float64          `json:"usagePercent"`
	UserPercent     float64          `json:"userPercent"`
	SystemPercent   float64          `json:"systemPercent"`
	IOWaitPercent   float64          `json:"iowaitPercent"`
	IdlePercent     float64          `json:"idlePercent"`
	StealPercent    float64          `json:"stealPercent"`
	FrequencyMHz    float64          `json:"frequencyMhz,omitempty"`
	MinFrequencyMHz float64          `json:"minFrequencyMhz,omitempty"`
	MaxFrequencyMHz float64          `json:"maxFrequencyMhz,omitempty"`
	Load1           float64          `json:"load1"`
	Load5           float64          `json:"load5"`
	Load15          float64          `json:"load15"`
	Processes       int              `json:"processes"`
	Running         int              `json:"running"`
	LogicalCores    int              `json:"logicalCores"`
	Cores           []CPUCoreMetrics `json:"cores"`
}

type MemoryMetrics struct {
	TotalBytes       uint64  `json:"totalBytes"`
	UsedBytes        uint64  `json:"usedBytes"`
	AvailableBytes   uint64  `json:"availableBytes"`
	FreeBytes        uint64  `json:"freeBytes"`
	BuffersBytes     uint64  `json:"buffersBytes"`
	CachedBytes      uint64  `json:"cachedBytes"`
	SwapTotalBytes   uint64  `json:"swapTotalBytes"`
	SwapUsedBytes    uint64  `json:"swapUsedBytes"`
	SwapFreeBytes    uint64  `json:"swapFreeBytes"`
	UsagePercent     float64 `json:"usagePercent"`
	SwapUsagePercent float64 `json:"swapUsagePercent"`
}

type NetworkInterfaceMetrics struct {
	Name              string   `json:"name"`
	OperState         string   `json:"operState,omitempty"`
	MAC               string   `json:"mac,omitempty"`
	SpeedMbps         int      `json:"speedMbps,omitempty"`
	Addresses         []string `json:"addresses,omitempty"`
	RXBytes           uint64   `json:"rxBytes"`
	TXBytes           uint64   `json:"txBytes"`
	RXRateBytesPerSec float64  `json:"rxRateBytesPerSec"`
	TXRateBytesPerSec float64  `json:"txRateBytesPerSec"`
	RXPackets         uint64   `json:"rxPackets"`
	TXPackets         uint64   `json:"txPackets"`
	RXErrors          uint64   `json:"rxErrors"`
	TXErrors          uint64   `json:"txErrors"`
	RXDropped         uint64   `json:"rxDropped"`
	TXDropped         uint64   `json:"txDropped"`
}

type NetworkMetrics struct {
	Interfaces        []NetworkInterfaceMetrics `json:"interfaces"`
	TotalRXBytes      uint64                    `json:"totalRxBytes"`
	TotalTXBytes      uint64                    `json:"totalTxBytes"`
	RXRateBytesPerSec float64                   `json:"rxRateBytesPerSec"`
	TXRateBytesPerSec float64                   `json:"txRateBytesPerSec"`
}

type DiskUsageMetrics struct {
	Mountpoint     string  `json:"mountpoint"`
	Device         string  `json:"device,omitempty"`
	FSType         string  `json:"fsType,omitempty"`
	TotalBytes     uint64  `json:"totalBytes"`
	UsedBytes      uint64  `json:"usedBytes"`
	AvailableBytes uint64  `json:"availableBytes"`
	UsagePercent   float64 `json:"usagePercent"`
}

type DiskMetrics struct {
	Filesystems     []DiskUsageMetrics `json:"filesystems"`
	MaxUsagePercent float64            `json:"maxUsagePercent"`
}

type ThermalZone struct {
	Name  string  `json:"name"`
	Type  string  `json:"type"`
	TempC float64 `json:"tempC"`
}

type CPUGovernorState struct {
	Core     int    `json:"core"`
	Governor string `json:"governor"`
}

type CPUPolicy struct {
	Supported          bool               `json:"supported"`
	Driver             string             `json:"driver,omitempty"`
	Governor           string             `json:"governor,omitempty"`
	AvailableGovernors []string           `json:"availableGovernors"`
	CPUs               []CPUGovernorState `json:"cpus"`
	MinFrequencyKHz    uint64             `json:"minFrequencyKHz,omitempty"`
	MaxFrequencyKHz    uint64             `json:"maxFrequencyKHz,omitempty"`
	Message            string             `json:"message,omitempty"`
}

type CPUHardwareInfo struct {
	Model              string   `json:"model"`
	Vendor             string   `json:"vendor,omitempty"`
	Architecture       string   `json:"architecture"`
	LogicalCores       int      `json:"logicalCores"`
	PhysicalCores      int      `json:"physicalCores,omitempty"`
	CacheKB            int      `json:"cacheKb,omitempty"`
	Driver             string   `json:"driver,omitempty"`
	Governor           string   `json:"governor,omitempty"`
	AvailableGovernors []string `json:"availableGovernors"`
	MinFrequencyKHz    uint64   `json:"minFrequencyKHz,omitempty"`
	MaxFrequencyKHz    uint64   `json:"maxFrequencyKHz,omitempty"`
}

type OSInfo struct {
	Hostname      string  `json:"hostname"`
	PrettyName    string  `json:"prettyName"`
	KernelVersion string  `json:"kernelVersion"`
	Architecture  string  `json:"architecture"`
	UptimeSeconds float64 `json:"uptimeSeconds"`
}

type HardwareInfo struct {
	CPU              CPUHardwareInfo `json:"cpu"`
	MemoryTotalBytes uint64          `json:"memoryTotalBytes"`
	Temperatures     []ThermalZone   `json:"temperatures"`
}

type SoftwareInfo struct {
	VirtAgentVersion string          `json:"virtagentVersion"`
	LibvirtVersion   string          `json:"libvirtVersion,omitempty"`
	QEMUVersion      string          `json:"qemuVersion,omitempty"`
	SQLiteVersion    string          `json:"sqliteVersion,omitempty"`
	GoVersion        string          `json:"goVersion,omitempty"`
	Accel            string          `json:"accel,omitempty"`
	KVM              bool            `json:"kvm"`
	Services         []HealthService `json:"services"`
}

type MonitorSystemConfig struct {
	Listen                 string `json:"listen"`
	DataDir                string `json:"dataDir"`
	FileRoot               string `json:"fileRoot"`
	Bridge                 string `json:"bridge"`
	BridgeCIDR             string `json:"bridgeCidr"`
	LibvirtSocket          string `json:"libvirtSocket"`
	AccelMode              string `json:"accelMode"`
	VNCListen              string `json:"vncListen"`
	VNCShareListen         string `json:"vncShareListen"`
	StatusSyncSeconds      int    `json:"statusSyncSeconds"`
	UpdateRoot             string `json:"updateRoot"`
	UpdateScript           string `json:"updateScript"`
	MonitorEnabled         bool   `json:"monitorEnabled"`
	MonitorIntervalSeconds int    `json:"monitorIntervalSeconds"`
	MonitorRetentionDays   int    `json:"monitorRetentionDays"`
	MonitorDatabase        string `json:"monitorDatabase"`
	Version                string `json:"version"`
}

type MonitorConfigInfo struct {
	System    MonitorSystemConfig `json:"system"`
	OS        OSInfo              `json:"os"`
	Hardware  HardwareInfo        `json:"hardware"`
	Software  SoftwareInfo        `json:"software"`
	CPUPolicy CPUPolicy           `json:"cpuPolicy"`
}

type MonitorSettings struct {
	Enabled             bool       `json:"enabled"`
	IntervalSeconds     int        `json:"intervalSeconds"`
	RetentionDays       int        `json:"retentionDays"`
	DatabasePath        string     `json:"databasePath"`
	DatabaseSizeBytes   int64      `json:"databaseSizeBytes"`
	SampleCount         int64      `json:"sampleCount"`
	NetworkSampleCount  int64      `json:"networkSampleCount"`
	DiskSampleCount     int64      `json:"diskSampleCount"`
	ConfigSnapshotCount int64      `json:"configSnapshotCount"`
	OldestSampleAt      *time.Time `json:"oldestSampleAt,omitempty"`
	LatestSampleAt      *time.Time `json:"latestSampleAt,omitempty"`
	SQLiteVersion       string     `json:"sqliteVersion,omitempty"`
	LastSampleError     string     `json:"lastSampleError,omitempty"`
}

type MonitorSnapshot struct {
	Time         time.Time         `json:"time"`
	CPU          CPUMetrics        `json:"cpu"`
	Memory       MemoryMetrics     `json:"memory"`
	Network      NetworkMetrics    `json:"network"`
	Disk         DiskMetrics       `json:"disk"`
	OS           OSInfo            `json:"os"`
	Temperatures []ThermalZone     `json:"temperatures"`
	Hardware     HardwareInfo      `json:"hardware"`
	Software     SoftwareInfo      `json:"software"`
	CPUPolicy    CPUPolicy         `json:"cpuPolicy"`
	Settings     MonitorSettings   `json:"settings"`
	Config       MonitorConfigInfo `json:"config"`
}

type MonitorHistoryPoint struct {
	Time            time.Time `json:"time"`
	CPUPercent      float64   `json:"cpuPercent"`
	CPUFrequencyMHz float64   `json:"cpuFrequencyMhz,omitempty"`
	MemoryPercent   float64   `json:"memoryPercent"`
	SwapPercent     float64   `json:"swapPercent"`
	Load1           float64   `json:"load1"`
	NetRXBytes      uint64    `json:"netRxBytes"`
	NetTXBytes      uint64    `json:"netTxBytes"`
	NetRXRate       float64   `json:"netRxRate"`
	NetTXRate       float64   `json:"netTxRate"`
	DiskPercent     float64   `json:"diskPercent"`
	UptimeSeconds   float64   `json:"uptimeSeconds"`
}

type MonitorHistory struct {
	Window        string                `json:"window"`
	Since         time.Time             `json:"since"`
	Until         time.Time             `json:"until"`
	BucketSeconds int                   `json:"bucketSeconds"`
	Points        []MonitorHistoryPoint `json:"points"`
}

type MonitorConfigSnapshot struct {
	ID          int64             `json:"id"`
	Time        time.Time         `json:"time"`
	Reason      string            `json:"reason"`
	Fingerprint string            `json:"fingerprint,omitempty"`
	Config      MonitorConfigInfo `json:"config"`
}

type CPUGovernorRequest struct {
	Governor string `json:"governor"`
}

// ---------- scheduled background tasks ----------

type ScheduledTask struct {
	ID             string     `json:"id"`
	Name           string     `json:"name"`
	Description    string     `json:"description,omitempty"`
	Script         string     `json:"script"`
	ScheduleType   string     `json:"scheduleType"`      // daily | weekly
	TimeOfDay      string     `json:"timeOfDay"`         // HH:MM (24h)
	Weekday        int        `json:"weekday,omitempty"` // 1=Mon .. 7=Sun (weekly)
	TimeoutSeconds int        `json:"timeoutSeconds"`
	WorkingDir     string     `json:"workingDir,omitempty"`
	Enabled        bool       `json:"enabled"`
	CreatedAt      time.Time  `json:"createdAt"`
	UpdatedAt      time.Time  `json:"updatedAt"`
	CreatedBy      string     `json:"createdBy,omitempty"`
	NextRunAt      *time.Time `json:"nextRunAt,omitempty"`
	LastRunAt      *time.Time `json:"lastRunAt,omitempty"`
	LastFinishedAt *time.Time `json:"lastFinishedAt,omitempty"`
	LastStatus     string     `json:"lastStatus,omitempty"` // never|running|succeeded|failed|timeout|cancelled
	LastExitCode   *int       `json:"lastExitCode,omitempty"`
	LastDurationMs int64      `json:"lastDurationMs,omitempty"`
	LastError      string     `json:"lastError,omitempty"`
	LastRunID      string     `json:"lastRunId,omitempty"`
	RunCount       int        `json:"runCount"`
}

type ScheduledTaskRequest struct {
	Name           string `json:"name"`
	Description    string `json:"description"`
	Script         string `json:"script"`
	ScheduleType   string `json:"scheduleType"`
	TimeOfDay      string `json:"timeOfDay"`
	Weekday        int    `json:"weekday"`
	TimeoutSeconds int    `json:"timeoutSeconds"`
	WorkingDir     string `json:"workingDir"`
	Enabled        bool   `json:"enabled"`
}

type ScheduleEnabledRequest struct {
	Enabled bool `json:"enabled"`
}

type ScheduleRun struct {
	ID           string    `json:"id"`
	ScheduleID   string    `json:"scheduleId"`
	ScheduleName string    `json:"scheduleName"`
	Trigger      string    `json:"trigger"` // schedule | manual
	Actor        string    `json:"actor,omitempty"`
	Status       string    `json:"status"` // succeeded | failed | timeout | cancelled
	ExitCode     *int      `json:"exitCode,omitempty"`
	StartedAt    time.Time `json:"startedAt"`
	FinishedAt   time.Time `json:"finishedAt"`
	DurationMs   int64     `json:"durationMs"`
	Output       string    `json:"output,omitempty"`
	Error        string    `json:"error,omitempty"`
}
