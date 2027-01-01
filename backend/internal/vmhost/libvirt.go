// Package vmhost wraps libvirt (through the pure-Go libvirt RPC binding) and
// builds the libvirt domain XML used by VirtAgentOS.
package vmhost

import (
	"bytes"
	"encoding/xml"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"sync"

	"github.com/digitalocean/go-libvirt"
	"github.com/digitalocean/go-libvirt/socket/dialers"

	"virtagentos/internal/model"
	"virtagentos/internal/util"
)

// Client is a reconnecting, mutex-protected libvirt RPC client.
type Client struct {
	mu        sync.Mutex
	socket    string
	l         *libvirt.Libvirt
	connected bool
}

func New(socket string) *Client {
	return &Client{socket: socket}
}

func (c *Client) connectLocked() error {
	if c.connected && c.l != nil {
		return nil
	}
	d := dialers.NewLocal(dialers.WithSocket(c.socket))
	l := libvirt.NewWithDialer(d)
	if err := l.Connect(); err != nil {
		return fmt.Errorf("connect libvirt socket %s: %w", c.socket, err)
	}
	c.l = l
	c.connected = true
	return nil
}

func (c *Client) resetLocked() {
	if c.l != nil {
		_ = c.l.Disconnect()
	}
	c.l = nil
	c.connected = false
}

// call executes fn against a connected libvirt handle. It reconnects once if
// the connection was lost.
func (c *Client) call(fn func(l *libvirt.Libvirt) error) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if err := c.connectLocked(); err != nil {
		return err
	}
	err := fn(c.l)
	if err != nil && isConnectionError(err) {
		c.resetLocked()
		if cerr := c.connectLocked(); cerr != nil {
			return err
		}
		err = fn(c.l)
	}
	if err != nil && isConnectionError(err) {
		c.resetLocked()
	}
	return err
}

func isConnectionError(err error) bool {
	if err == nil {
		return false
	}
	var le *libvirt.Error
	if errors.As(err, &le) {
		return false
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "broken pipe") || strings.Contains(msg, "connection reset") ||
		strings.Contains(msg, "use of closed") || strings.Contains(msg, "eof") ||
		strings.Contains(msg, "socket") || strings.Contains(msg, "not connected")
}

func isNoDomain(err error) bool {
	if err == nil {
		return false
	}
	var le libvirt.Error
	if errors.As(err, &le) {
		return uint32(le.Code) == uint32(libvirt.ErrNoDomain)
	}
	var lep *libvirt.Error
	if errors.As(err, &lep) {
		return uint32(lep.Code) == uint32(libvirt.ErrNoDomain)
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "domain not found") || strings.Contains(msg, "no domain with matching")
}

// Ping checks the libvirt connection and returns the libvirt library version.
func (c *Client) Ping() (string, error) {
	var ver string
	err := c.call(func(l *libvirt.Libvirt) error {
		v, err := l.ConnectGetLibVersion()
		if err != nil {
			return err
		}
		ver = fmt.Sprintf("%d.%d.%d", v/1000000, (v/1000)%1000, v%1000)
		return nil
	})
	return ver, err
}

type StateInfo struct {
	State  string
	Reason string
	Active bool
}

func mapState(state int32, reason int32) StateInfo {
	si := StateInfo{Active: state == 1 || state == 2 || state == 3}
	switch libvirt.DomainState(state) {
	case libvirt.DomainRunning, libvirt.DomainBlocked:
		si.State = model.StateRunning
		si.Active = true
	case libvirt.DomainPaused:
		si.State = model.StatePaused
		si.Active = true
	case libvirt.DomainShutdown:
		si.State = model.StateShutdown
		si.Active = true
	case libvirt.DomainShutoff:
		si.Active = false
		switch libvirt.DomainShutoffReason(reason) {
		case libvirt.DomainShutoffCrashed:
			si.State = model.StateCrashed
			si.Reason = "crashed"
		case libvirt.DomainShutoffFailed:
			si.State = model.StateFailed
			si.Reason = "failed"
		case libvirt.DomainShutoffDestroyed:
			si.State = model.StateStopped
			si.Reason = "destroyed"
		case libvirt.DomainShutoffShutdown:
			si.State = model.StateStopped
			si.Reason = "shutdown"
		default:
			si.State = model.StateStopped
			si.Reason = "shutoff"
		}
	case libvirt.DomainCrashed:
		si.State = model.StateCrashed
		si.Reason = "crashed"
	case libvirt.DomainPmsuspended:
		si.State = model.StatePaused
		si.Reason = "suspended"
	default:
		si.State = model.StateUnknown
	}
	return si
}

func (c *Client) State(name string) (StateInfo, error) {
	var out StateInfo
	err := c.call(func(l *libvirt.Libvirt) error {
		dom, err := l.DomainLookupByName(name)
		if err != nil {
			return err
		}
		st, reason, err := l.DomainGetState(dom, 0)
		if err != nil {
			return err
		}
		out = mapState(st, reason)
		return nil
	})
	return out, err
}

func (c *Client) Exists(name string) (bool, error) {
	err := c.call(func(l *libvirt.Libvirt) error {
		_, err := l.DomainLookupByName(name)
		return err
	})
	if err == nil {
		return true, nil
	}
	if isNoDomain(err) {
		return false, nil
	}
	return false, err
}

func (c *Client) Info(name string) (*model.VMRuntime, error) {
	var rt model.VMRuntime
	err := c.call(func(l *libvirt.Libvirt) error {
		dom, err := l.DomainLookupByName(name)
		if err != nil {
			return err
		}
		st, reason, err := l.DomainGetState(dom, 0)
		if err != nil {
			return err
		}
		si := mapState(st, reason)
		_, maxMem, mem, nrCPU, cpuTime, ierr := l.DomainGetInfo(dom)
		if ierr != nil {
			return ierr
		}
		rt.State = si.State
		rt.Reason = si.Reason
		rt.Active = si.Active
		rt.MaxMemoryKiB = maxMem
		rt.MemoryKiB = mem
		rt.NrVirtCPU = nrCPU
		rt.CPUTimeNs = cpuTime
		if si.Active {
			flags := libvirt.DomainXMLFlags(0)
			xmlDesc, xerr := l.DomainGetXMLDesc(dom, flags)
			if xerr != nil {
				xmlDesc, _ = l.DomainGetXMLDesc(dom, libvirt.DomainXMLInactive)
			}
			port, listen := ParseVNC(xmlDesc)
			rt.VNCPort = port
			_ = listen
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &rt, nil
}

// DomainSpec describes the libvirt domain XML generated for a VM.
type DomainSpec struct {
	Name           string
	UUID           string
	VCPUs          int
	MemoryMiB      int
	MaxMemoryMiB   int
	DiskPath       string
	TapName        string
	MAC            string
	Bridge         string
	SerialLog      string
	ScriptPath     string
	DownScriptPath string
	Accel          string // kvm | qemu
	VNCListen      string
	VNCPort        int
	VNCPassword    string
	CloudInitISO   string
	ISOPath        string
	BootISO        bool
	BootOrder      []string
	BootMenu       bool
	PCIDevices     []string

	// Extended configuration.
	Disks         []model.VMDisk
	NICs          []model.VMNIC
	Firmware      string
	LoaderPath    string
	NVRAMPath     string
	NVRAMTemplate string
	CPUMode       string
	CPUModel      string
	CPUSockets    int
	CPUCores      int
	CPUThreads    int
	VideoModel    string
	VideoMemoryKB int
	VideoHeads    int
	USBEnabled    bool
	InputTablet   bool
	USBDevices    []model.USBDevice
}

func esc(s string) string {
	var b bytes.Buffer
	_ = xml.EscapeText(&b, []byte(s))
	return b.String()
}

// DiskTargetDevs returns the libvirt target device name for every disk. If a
// disk already has TargetDev that value is kept; otherwise a deterministic,
// collision-free name is assigned (sda/sdb are reserved for optical media).
func DiskTargetDevs(disks []model.VMDisk) []string {
	out := make([]string, len(disks))
	used := map[string]bool{"sda": true, "sdb": true}
	counters := map[string]int{}
	for i, d := range disks {
		if d.TargetDev != "" && !used[d.TargetDev] {
			out[i] = d.TargetDev
			used[d.TargetDev] = true
			continue
		}
		prefix := "sd"
		start := 2 // sdc onwards, keep sda/sdb for ISO/cloud-init cdroms
		switch d.Bus {
		case "virtio":
			prefix = "vd"
			start = 0
		case "ide":
			prefix = "hd"
			start = 0
		}
		for {
			n := counters[prefix] + start
			counters[prefix]++
			name := fmt.Sprintf("%s%c", prefix, 'a'+n)
			if !used[name] {
				out[i] = name
				used[name] = true
				break
			}
		}
	}
	return out
}

func normalizeDisk(d model.VMDisk) model.VMDisk {
	if d.Format == "" {
		d.Format = "qcow2"
	}
	if d.Bus == "" {
		d.Bus = "virtio"
	}
	if d.Discard == "" {
		d.Discard = "ignore"
	}
	return d
}

func buildDiskXML(d model.VMDisk, targetDev string) string {
	d = normalizeDisk(d)
	attrs := fmt.Sprintf("name='qemu' type='%s'", esc(d.Format))
	if d.Cache != "" && d.Cache != "default" {
		attrs += fmt.Sprintf(" cache='%s'", esc(d.Cache))
	}
	if d.IO != "" && d.IO != "default" {
		attrs += fmt.Sprintf(" io='%s'", esc(d.IO))
	}
	if d.Discard == "unmap" {
		attrs += " discard='unmap'"
	}
	ro := ""
	if d.Readonly {
		ro = "\n      <readonly/>"
	}
	return fmt.Sprintf(`    <disk type='file' device='disk'>
      <driver %s/>
      <source file='%s'/>
      <target dev='%s' bus='%s'/>%s
    </disk>`, attrs, esc(d.Path), esc(targetDev), esc(d.Bus), ro)
}

func normalizeNIC(n model.VMNIC) model.VMNIC {
	if n.Model == "" {
		n.Model = "virtio"
	}
	return n
}

func buildNICXML(n model.VMNIC, scriptPath, downScriptPath string) string {
	n = normalizeNIC(n)
	return fmt.Sprintf(`    <interface type='ethernet'>
      <mac address='%s'/>
      <target dev='%s'/>
      <script path='%s'/>
      <downscript path='%s'/>
      <model type='%s'/>
    </interface>`, esc(n.MAC), esc(n.TapName), esc(scriptPath), esc(downScriptPath), esc(n.Model))
}

func buildCPUXML(s DomainSpec, domainType string) string {
	mode := strings.TrimSpace(s.CPUMode)
	if mode == "" {
		if domainType == "kvm" {
			mode = "host-passthrough"
		} else if s.CPUModel != "" {
			mode = "custom"
		}
	}
	hasTopo := s.CPUSockets > 0 && s.CPUCores > 0 && s.CPUThreads > 0
	if mode == "" {
		return ""
	}
	var inner strings.Builder
	if mode == "custom" && s.CPUModel != "" {
		fmt.Fprintf(&inner, "    <model fallback='allow'>%s</model>\n", esc(s.CPUModel))
	}
	if hasTopo {
		fmt.Fprintf(&inner, "    <topology sockets='%d' cores='%d' threads='%d'/>\n", s.CPUSockets, s.CPUCores, s.CPUThreads)
	}
	if inner.Len() == 0 {
		switch mode {
		case "host-passthrough":
			return "  <cpu mode='host-passthrough' check='none'/>\n"
		case "host-model":
			return "  <cpu mode='host-model' check='none'/>\n"
		default:
			return fmt.Sprintf("  <cpu mode='%s' check='none'/>\n", esc(mode))
		}
	}
	return fmt.Sprintf("  <cpu mode='%s' check='none'>\n%s  </cpu>\n", esc(mode), inner.String())
}

func buildVideoXML(s DomainSpec) string {
	model := strings.TrimSpace(s.VideoModel)
	if model == "" {
		model = "virtio"
	}
	if model == "none" {
		return ""
	}
	heads := s.VideoHeads
	if heads <= 0 {
		heads = 1
	}
	vram := s.VideoMemoryKB
	if model == "qxl" {
		if vram <= 0 {
			vram = 65536
		}
		ram := 65536
		if vram < ram {
			ram = vram
		}
		vgamem := 16384
		if vram < vgamem {
			vgamem = vram
		}
		return fmt.Sprintf(`    <video>
      <model type='qxl' ram='%d' vram='%d' vgamem='%d' heads='%d' primary='yes'/>
    </video>`, ram, vram, vgamem, heads)
	}
	if vram > 0 && model != "virtio" {
		return fmt.Sprintf(`    <video>
      <model type='%s' vram='%d' heads='%d' primary='yes'/>
    </video>`, esc(model), vram, heads)
	}
	return fmt.Sprintf(`    <video>
      <model type='%s' heads='%d' primary='yes'/>
    </video>`, esc(model), heads)
}

// BuildDomainXML renders persistent libvirt domain XML for a VM.
func BuildDomainXML(s DomainSpec) string {
	domainType := "kvm"
	if s.Accel == "qemu" {
		domainType = "qemu"
	}
	listen := s.VNCListen
	if listen == "" {
		listen = "127.0.0.1"
	}
	cpuLine := buildCPUXML(s, domainType)

	// Normalize legacy single-disk/NIC callers into the list representation.
	disks := s.Disks
	if len(disks) == 0 && s.DiskPath != "" {
		disks = []model.VMDisk{{Path: s.DiskPath, SizeGiB: 1, Format: "qcow2", Bus: "virtio"}}
	}
	nicList := s.NICs
	if len(nicList) == 0 && s.TapName != "" {
		nicList = []model.VMNIC{{TapName: s.TapName, MAC: s.MAC, Model: "virtio", Network: s.Bridge}}
	}
	targetDevs := DiskTargetDevs(disks)

	var diskXML strings.Builder
	for i, d := range disks {
		if d.Path == "" {
			continue
		}
		diskXML.WriteString("\n" + buildDiskXML(d, targetDevs[i]))
	}

	var isoDisk string
	if s.ISOPath != "" {
		isoDisk = fmt.Sprintf(`
    <disk type='file' device='cdrom'>
      <driver name='qemu' type='raw'/>
      <source file='%s'/>
      <target dev='sda' bus='sata'/>
      <readonly/>
    </disk>`, esc(s.ISOPath))
	}
	var cloudDisk string
	if s.CloudInitISO != "" {
		cloudDisk = fmt.Sprintf(`
    <disk type='file' device='cdrom'>
      <driver name='qemu' type='raw'/>
      <source file='%s'/>
      <target dev='sdb' bus='sata'/>
      <readonly/>
    </disk>`, esc(s.CloudInitISO))
	}

	// Boot order: explicit order wins; otherwise preserve the historical
	// disk-first / ISO-first behavior.
	var order []string
	if len(s.BootOrder) > 0 {
		order = s.BootOrder
	} else if s.ISOPath != "" {
		if s.BootISO {
			order = []string{"cdrom", "hd"}
		} else {
			order = []string{"hd", "cdrom"}
		}
	} else {
		order = []string{"hd"}
	}
	var bootXML strings.Builder
	for _, dev := range order {
		fmt.Fprintf(&bootXML, "    <boot dev='%s'/>\n", esc(dev))
	}
	if s.BootMenu {
		bootXML.WriteString("    <bootmenu enable='yes'/>\n")
	}

	osExtra := ""
	if strings.EqualFold(s.Firmware, "uefi") && s.LoaderPath != "" {
		osExtra += fmt.Sprintf("    <loader readonly='yes' type='pflash'>%s</loader>\n", esc(s.LoaderPath))
		if s.NVRAMPath != "" {
			if s.NVRAMTemplate != "" {
				osExtra += fmt.Sprintf("    <nvram template='%s'>%s</nvram>\n", esc(s.NVRAMTemplate), esc(s.NVRAMPath))
			} else {
				osExtra += fmt.Sprintf("    <nvram>%s</nvram>\n", esc(s.NVRAMPath))
			}
		}
	}

	var ifaces strings.Builder
	for _, n := range nicList {
		if n.TapName == "" {
			continue
		}
		ifaces.WriteString("\n" + buildNICXML(n, s.ScriptPath, s.DownScriptPath))
	}

	var pciHostdevs strings.Builder
	for _, raw := range s.PCIDevices {
		addr, err := util.ParsePCIAddress(raw)
		if err != nil {
			continue
		}
		fmt.Fprintf(&pciHostdevs, `
    <hostdev mode='subsystem' type='pci' managed='yes'>
      <source>
        <address domain='0x%04x' bus='0x%02x' slot='0x%02x' function='0x%x'/>
      </source>
    </hostdev>`, addr.Domain, addr.Bus, addr.Slot, addr.Function)
	}
	usbXML := ""
	if s.USBEnabled || s.InputTablet || len(s.USBDevices) > 0 {
		usbXML += "\n    <controller type='usb' index='0' model='qemu-xhci' ports='15'/>"
	}
	if s.InputTablet {
		usbXML += "\n    <input type='tablet' bus='usb'/>"
	}
	for _, dev := range s.USBDevices {
		vendor := strings.TrimPrefix(strings.ToLower(strings.TrimSpace(dev.VendorID)), "0x")
		product := strings.TrimPrefix(strings.ToLower(strings.TrimSpace(dev.ProductID)), "0x")
		if len(vendor) != 4 || len(product) != 4 {
			continue
		}
		usbXML += fmt.Sprintf(`
    <hostdev mode='subsystem' type='usb' managed='yes'>
      <source>
        <vendor id='0x%s'/>
        <product id='0x%s'/>
      </source>
    </hostdev>`, vendor, product)
	}

	vncPort := "-1"
	autoport := "yes"
	if s.VNCPort > 0 {
		vncPort = fmt.Sprintf("%d", s.VNCPort)
		autoport = "no"
	}
	vncPass := ""
	if s.VNCPassword != "" {
		vncPass = fmt.Sprintf(" passwd='%s'", esc(s.VNCPassword))
	}
	graphicsXML := fmt.Sprintf("    <graphics type='vnc' port='%s' autoport='%s' listen='%s'%s/>", vncPort, autoport, esc(listen), vncPass)

	maxMem := s.MaxMemoryMiB
	if maxMem < s.MemoryMiB {
		maxMem = s.MemoryMiB
	}
	videoXML := buildVideoXML(s)

	return fmt.Sprintf(`<domain type='%s'>
  <name>%s</name>
  <uuid>%s</uuid>
  <description>Managed by VirtAgentOS</description>
  <memory unit='MiB'>%d</memory>
  <currentMemory unit='MiB'>%d</currentMemory>
  <vcpu placement='static'>%d</vcpu>
  <os>
    <type arch='x86_64' machine='q35'>hvm</type>
%s%s  </os>
  <features>
    <acpi/>
    <apic/>
  </features>
%s  <clock offset='utc'/>
  <on_poweroff>destroy</on_poweroff>
  <on_reboot>restart</on_reboot>
  <on_crash>destroy</on_crash>
  <devices>
    <emulator>/usr/bin/qemu-system-x86_64</emulator>%s%s%s
%s
    <serial type='file'>
      <source path='%s' append='on'/>
      <target port='0'/>
    </serial>
    <console type='pty'>
      <target type='serial' port='0'/>
    </console>
%s
%s
    <memballoon model='virtio'/>
    <rng model='virtio'>
      <backend model='random'>/dev/urandom</backend>
    </rng>%s%s
  </devices>
</domain>`, esc(domainType), esc(s.Name), esc(s.UUID), maxMem, s.MemoryMiB, s.VCPUs, osExtra, bootXML.String(), cpuLine, diskXML.String(), isoDisk, cloudDisk, ifaces.String(), esc(s.SerialLog), graphicsXML, videoXML, pciHostdevs.String(), usbXML)
}

func (c *Client) Define(xmlDesc string) error {
	return c.call(func(l *libvirt.Libvirt) error {
		_, err := l.DomainDefineXML(xmlDesc)
		return err
	})
}

func (c *Client) Start(name string) error {
	return c.call(func(l *libvirt.Libvirt) error {
		dom, err := l.DomainLookupByName(name)
		if err != nil {
			return err
		}
		return l.DomainCreate(dom)
	})
}

func (c *Client) Shutdown(name string) error {
	return c.call(func(l *libvirt.Libvirt) error {
		dom, err := l.DomainLookupByName(name)
		if err != nil {
			return err
		}
		return l.DomainShutdown(dom)
	})
}

func (c *Client) Destroy(name string) error {
	return c.call(func(l *libvirt.Libvirt) error {
		dom, err := l.DomainLookupByName(name)
		if err != nil {
			return err
		}
		return l.DomainDestroy(dom)
	})
}

func (c *Client) Reboot(name string) error {
	return c.call(func(l *libvirt.Libvirt) error {
		dom, err := l.DomainLookupByName(name)
		if err != nil {
			return err
		}
		return l.DomainReboot(dom, 0)
	})
}

func (c *Client) Undefine(name string) error {
	return c.call(func(l *libvirt.Libvirt) error {
		dom, err := l.DomainLookupByName(name)
		if err != nil {
			if isNoDomain(err) {
				return nil
			}
			return err
		}
		if err := l.DomainUndefine(dom); err != nil {
			// A crashed/shutoff domain with stale managed state, snapshots or
			// UEFI NVRAM can be retried with explicit undefine flags.
			flags := libvirt.DomainUndefineManagedSave | libvirt.DomainUndefineSnapshotsMetadata | libvirt.DomainUndefineNvram
			if uerr := l.DomainUndefineFlags(dom, flags); uerr != nil {
				return err
			}
		}
		return nil
	})
}

// UpdateDeviceLive applies a live device update (for example ejecting a CD-ROM
// medium) to a running domain without touching its persistent definition.
func (c *Client) UpdateDeviceLive(name, deviceXML string) error {
	return c.call(func(l *libvirt.Libvirt) error {
		dom, err := l.DomainLookupByName(name)
		if err != nil {
			return err
		}
		return l.DomainUpdateDeviceFlags(dom, deviceXML, libvirt.DomainDeviceModifyLive)
	})
}

// SetMemoryLive changes the current balloon memory of a running domain.
func (c *Client) SetMemoryLive(name string, memoryMiB int) error {
	return c.call(func(l *libvirt.Libvirt) error {
		dom, err := l.DomainLookupByName(name)
		if err != nil {
			return err
		}
		return l.DomainSetMemoryFlags(dom, uint64(memoryMiB)*1024, uint32(libvirt.DomainMemLive))
	})
}

// BlockResize resizes a running domain's block device to sizeBytes.
func (c *Client) BlockResize(name, targetDev string, sizeBytes uint64) error {
	return c.call(func(l *libvirt.Libvirt) error {
		dom, err := l.DomainLookupByName(name)
		if err != nil {
			return err
		}
		return l.DomainBlockResize(dom, targetDev, sizeBytes, libvirt.DomainBlockResizeBytes)
	})
}

// CreateSnapshot creates an internal snapshot on a stopped domain.
func (c *Client) CreateSnapshot(name, snapshotXML string) error {
	return c.call(func(l *libvirt.Libvirt) error {
		dom, err := l.DomainLookupByName(name)
		if err != nil {
			return err
		}
		_, err = l.DomainSnapshotCreateXML(dom, snapshotXML, 0)
		return err
	})
}

// RevertSnapshot restores a domain to a named snapshot.
func (c *Client) RevertSnapshot(name, snapshot string) error {
	return c.call(func(l *libvirt.Libvirt) error {
		dom, err := l.DomainLookupByName(name)
		if err != nil {
			return err
		}
		snap, err := l.DomainSnapshotLookupByName(dom, snapshot, 0)
		if err != nil {
			return err
		}
		return l.DomainRevertToSnapshot(snap, 0)
	})
}

// DeleteSnapshot deletes a named snapshot and its metadata.
func (c *Client) DeleteSnapshot(name, snapshot string) error {
	return c.call(func(l *libvirt.Libvirt) error {
		dom, err := l.DomainLookupByName(name)
		if err != nil {
			return err
		}
		snap, err := l.DomainSnapshotLookupByName(dom, snapshot, 0)
		if err != nil {
			return err
		}
		return l.DomainSnapshotDelete(snap, libvirt.DomainSnapshotDeleteChildren)
	})
}

// DeleteAllSnapshots removes every snapshot of a domain (best effort).
func (c *Client) DeleteAllSnapshots(name string) error {
	return c.call(func(l *libvirt.Libvirt) error {
		dom, err := l.DomainLookupByName(name)
		if err != nil {
			return err
		}
		names, err := l.DomainSnapshotListNames(dom, 1024, 0)
		if err != nil {
			return nil
		}
		for _, n := range names {
			snap, serr := l.DomainSnapshotLookupByName(dom, n, 0)
			if serr != nil {
				continue
			}
			_ = l.DomainSnapshotDelete(snap, libvirt.DomainSnapshotDeleteChildren)
		}
		return nil
	})
}

// Screenshot captures the current graphical framebuffer as an image.
func (c *Client) Screenshot(name string) ([]byte, string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if err := c.connectLocked(); err != nil {
		return nil, "", err
	}
	dom, err := c.l.DomainLookupByName(name)
	if err != nil {
		if isNoDomain(err) {
			return nil, "", fmt.Errorf("domain %s not found", name)
		}
		return nil, "", err
	}
	var buf bytes.Buffer
	mime, err := c.l.DomainScreenshot(dom, &buf, 0, 0)
	if err != nil {
		return nil, "", err
	}
	m := "image/png"
	if len(mime) > 0 && mime[0] != "" {
		m = mime[0]
	}
	return buf.Bytes(), m, nil
}

// DomainXML returns libvirt's live (if active) or inactive XML.
func (c *Client) DomainXML(name string) (string, error) {
	var out string
	err := c.call(func(l *libvirt.Libvirt) error {
		dom, err := l.DomainLookupByName(name)
		if err != nil {
			return err
		}
		x, err := l.DomainGetXMLDesc(dom, 0)
		if err != nil {
			x, err = l.DomainGetXMLDesc(dom, libvirt.DomainXMLInactive)
		}
		if err != nil {
			return err
		}
		out = x
		return nil
	})
	return out, err
}

var vncRe = regexp.MustCompile(`<graphics[^>]*type=['"]vnc['"][^>]*>`)
var portRe = regexp.MustCompile(`port=['"](-?\d+)['"]`)
var listenRe = regexp.MustCompile(`listen=['"]([^'"]+)['"]`)

// ParseVNC extracts the first VNC graphics port and listen address from domain XML.
func ParseVNC(xmlDesc string) (port int, listen string) {
	tag := vncRe.FindString(xmlDesc)
	if tag == "" {
		return 0, ""
	}
	if m := portRe.FindStringSubmatch(tag); len(m) == 2 {
		_, _ = fmt.Sscanf(m[1], "%d", &port)
	}
	if m := listenRe.FindStringSubmatch(tag); len(m) == 2 {
		listen = m[1]
	}
	if port < 0 {
		port = 0
	}
	return port, listen
}

// VNCConnectHost maps a libvirt VNC listen address to a concrete address that
// virtagent can connect to locally (wildcard listens become loopback).
func VNCConnectHost(listen string) string {
	host := strings.TrimSpace(listen)
	host = strings.TrimPrefix(host, "[")
	host = strings.TrimSuffix(host, "]")
	switch host {
	case "", "0.0.0.0", "*", "localhost":
		return "127.0.0.1"
	case "::":
		return "::1"
	default:
		return host
	}
}

func NotFound(err error) bool { return isNoDomain(err) }
