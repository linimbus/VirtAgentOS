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
	DiskPath       string
	TapName        string
	MAC            string
	Bridge         string
	SerialLog      string
	ScriptPath     string
	DownScriptPath string
	Accel          string // kvm | qemu
	VNCListen      string
	CloudInitISO   string
	ISOPath        string
	BootISO        bool
	PCIDevices     []string
}

func esc(s string) string {
	var b bytes.Buffer
	_ = xml.EscapeText(&b, []byte(s))
	return b.String()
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
	cpuLine := ""
	if domainType == "kvm" {
		cpuLine = "  <cpu mode='host-passthrough' check='none'/>\n"
	}
	var iface string
	if s.TapName != "" {
		iface = fmt.Sprintf(`    <interface type='ethernet'>
      <mac address='%s'/>
      <target dev='%s'/>
      <script path='%s'/>
      <downscript path='%s'/>
      <model type='virtio'/>
    </interface>`, esc(s.MAC), esc(s.TapName), esc(s.ScriptPath), esc(s.DownScriptPath))
	}
	bootLines := "    <boot dev='hd'/>\n"
	var isoDisk string
	if s.ISOPath != "" {
		if s.BootISO {
			bootLines = "    <boot dev='cdrom'/>\n    <boot dev='hd'/>\n"
		} else {
			bootLines = "    <boot dev='hd'/>\n    <boot dev='cdrom'/>\n"
		}
		isoDisk = fmt.Sprintf(`
    <disk type='file' device='cdrom'>
      <driver name='qemu' type='raw'/>
      <source file='%s'/>
      <target dev='sda' bus='sata'/>
      <readonly/>
    </disk>`, esc(s.ISOPath))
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
	return fmt.Sprintf(`<domain type='%s'>
  <name>%s</name>
  <uuid>%s</uuid>
  <description>Managed by VirtAgentOS</description>
  <memory unit='MiB'>%d</memory>
  <currentMemory unit='MiB'>%d</currentMemory>
  <vcpu placement='static'>%d</vcpu>
  <os>
    <type arch='x86_64' machine='q35'>hvm</type>
%s  </os>
  <features>
    <acpi/>
    <apic/>
  </features>
%s  <clock offset='utc'/>
  <on_poweroff>destroy</on_poweroff>
  <on_reboot>restart</on_reboot>
  <on_crash>destroy</on_crash>
  <devices>
    <emulator>/usr/bin/qemu-system-x86_64</emulator>
    <disk type='file' device='disk'>
      <driver name='qemu' type='qcow2'/>
      <source file='%s'/>
      <target dev='vda' bus='virtio'/>
    </disk>%s
%s
    <serial type='file'>
      <source path='%s' append='on'/>
      <target port='0'/>
    </serial>
    <console type='pty'>
      <target type='serial' port='0'/>
    </console>
    <graphics type='vnc' port='-1' autoport='yes' listen='%s'/>
    <video>
      <model type='virtio' heads='1' primary='yes'/>
    </video>
    <memballoon model='virtio'/>
    <rng model='virtio'>
      <backend model='random'>/dev/urandom</backend>
    </rng>%s
  </devices>
</domain>`, esc(domainType), esc(s.Name), esc(s.UUID), s.MemoryMiB, s.MemoryMiB, s.VCPUs, bootLines, cpuLine, esc(s.DiskPath), isoDisk, iface, esc(s.SerialLog), esc(listen), pciHostdevs.String())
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
			// A crashed/shutoff domain with stale managed state can be retried with flags.
			if uerr := l.DomainUndefineFlags(dom, libvirt.DomainUndefineManagedSave|libvirt.DomainUndefineSnapshotsMetadata); uerr != nil {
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
