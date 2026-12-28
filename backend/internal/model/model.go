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

// VM is the persisted configuration of a virtual machine. Runtime fields are
// populated on read and are never written back to the configuration file.
type VM struct {
	ID           string         `json:"id"`
	Name         string         `json:"name"`
	Description  string         `json:"description,omitempty"`
	VCPUs        int            `json:"vcpus"`
	MemoryMiB    int            `json:"memoryMiB"`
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
