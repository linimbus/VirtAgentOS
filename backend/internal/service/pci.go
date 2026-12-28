package service

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"virtagentos/internal/config"
	"virtagentos/internal/model"
	"virtagentos/internal/util"
)

// PCIService discovers host PCI/PCIe functions from sysfs and validates
// passthrough selections for VM creation.
type PCIService struct {
	sysfsRoot  string
	vfioDevice string
}

func NewPCIService(cfg config.Config) *PCIService {
	root := strings.TrimSpace(cfg.PCISysfsRoot)
	if root == "" {
		root = "/sys/bus/pci/devices"
	}
	vfio := strings.TrimSpace(cfg.VFIODevice)
	if vfio == "" {
		vfio = "/dev/vfio/vfio"
	}
	return &PCIService{sysfsRoot: root, vfioDevice: vfio}
}

// NewPCIServiceWithRoot is used by tests and custom deployments.
func NewPCIServiceWithRoot(sysfsRoot, vfioDevice string) *PCIService {
	if strings.TrimSpace(sysfsRoot) == "" {
		sysfsRoot = "/sys/bus/pci/devices"
	}
	if strings.TrimSpace(vfioDevice) == "" {
		vfioDevice = "/dev/vfio/vfio"
	}
	return &PCIService{sysfsRoot: sysfsRoot, vfioDevice: vfioDevice}
}

func readSysfsText(path string) string {
	b, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(b))
}

func parseSysfsHex(s string) (uint64, bool) {
	s = strings.TrimSpace(strings.ToLower(s))
	s = strings.TrimPrefix(s, "0x")
	if s == "" {
		return 0, false
	}
	v, err := strconv.ParseUint(s, 16, 32)
	return v, err == nil
}

func sysfsLinkBase(path string) string {
	target, err := os.Readlink(path)
	if err != nil {
		return ""
	}
	return filepath.Base(strings.TrimRight(target, "/"))
}

// List scans sysfs for usable PCI functions. PCI bridges (base class 0x06) are
// omitted because they are not meaningful passthrough targets for a guest.
func (s *PCIService) List() ([]model.PCIDevice, error) {
	devices := []model.PCIDevice{}
	entries, err := os.ReadDir(s.sysfsRoot)
	if err != nil {
		if os.IsNotExist(err) {
			return devices, nil
		}
		return nil, fmt.Errorf("读取 PCI 设备目录 %s 失败: %w", s.sysfsRoot, err)
	}
	for _, ent := range entries {
		name := ent.Name()
		addr, aerr := util.ParsePCIAddress(name)
		if aerr != nil || addr.String() != strings.ToLower(name) {
			continue
		}
		dir := filepath.Join(s.sysfsRoot, name)
		fi, serr := os.Stat(dir)
		if serr != nil || !fi.IsDir() {
			continue
		}
		vendorNum, vok := parseSysfsHex(readSysfsText(filepath.Join(dir, "vendor")))
		deviceNum, dok := parseSysfsHex(readSysfsText(filepath.Join(dir, "device")))
		classNum, cok := parseSysfsHex(readSysfsText(filepath.Join(dir, "class")))
		if !cok {
			continue
		}
		base := uint8((classNum >> 16) & 0xff)
		sub := uint8((classNum >> 8) & 0xff)
		progIF := uint8(classNum & 0xff)
		if base == 0x06 {
			continue
		}
		group := 0
		if g := sysfsLinkBase(filepath.Join(dir, "iommu_group")); g != "" {
			if n, err := strconv.Atoi(g); err == nil {
				group = n
			}
		}
		dev := model.PCIDevice{
			Address:    addr.String(),
			Domain:     fmt.Sprintf("%04x", addr.Domain),
			Bus:        fmt.Sprintf("%02x", addr.Bus),
			Slot:       fmt.Sprintf("%02x", addr.Slot),
			Function:   fmt.Sprintf("%x", addr.Function),
			ClassCode:  fmt.Sprintf("0x%06x", classNum),
			ClassName:  pciClassName(base, sub, progIF),
			VendorID:   "0x0000",
			DeviceID:   "0x0000",
			Driver:     sysfsLinkBase(filepath.Join(dir, "driver")),
			IOMMUGroup: group,
			BootVGA:    readSysfsText(filepath.Join(dir, "boot_vga")) == "1",
		}
		if vok {
			dev.VendorID = fmt.Sprintf("0x%04x", vendorNum)
			dev.VendorName = pciVendorName(vendorNum)
		}
		if dok {
			dev.DeviceID = fmt.Sprintf("0x%04x", deviceNum)
		}
		devices = append(devices, dev)
	}
	sort.Slice(devices, func(i, j int) bool { return devices[i].Address < devices[j].Address })
	return devices, nil
}

// Info returns PCI devices and host IOMMU/VFIO readiness hints.
func (s *PCIService) Info() (model.PCIInfo, error) {
	devices, err := s.List()
	if err != nil {
		return model.PCIInfo{}, err
	}
	info := model.PCIInfo{Devices: devices}
	for _, d := range devices {
		if d.IOMMUGroup > 0 {
			info.IOMMUEnabled = true
			break
		}
	}
	if fi, serr := os.Stat(s.vfioDevice); serr == nil && !fi.IsDir() {
		info.VFIOAvailable = true
	}
	return info, nil
}

// Validate normalises and validates PCI addresses against the host device list.
func (s *PCIService) Validate(addresses []string) ([]string, error) {
	out := make([]string, 0, len(addresses))
	seen := map[string]bool{}
	for _, raw := range addresses {
		addr, err := util.NormalizePCIAddress(raw)
		if err != nil {
			return nil, err
		}
		if seen[addr] {
			return nil, fmt.Errorf("PCI 设备重复选择: %s", addr)
		}
		seen[addr] = true
		out = append(out, addr)
	}
	if len(out) == 0 {
		return out, nil
	}
	devices, err := s.List()
	if err != nil {
		return nil, err
	}
	available := map[string]bool{}
	for _, d := range devices {
		available[d.Address] = true
	}
	for _, addr := range out {
		if !available[addr] {
			return nil, fmt.Errorf("PCI 设备 %s 不存在或不可直通（可用 virtagent pci list 查看宿主机设备）", addr)
		}
	}
	return out, nil
}

func pciClassName(base, sub, progIF uint8) string {
	switch base {
	case 0x01:
		switch sub {
		case 0x00:
			return "SCSI storage controller"
		case 0x01:
			return "IDE interface"
		case 0x05:
			return "ATA controller"
		case 0x06:
			return "SATA controller"
		case 0x07:
			return "Serial Attached SCSI controller"
		case 0x08:
			return "Non-Volatile memory controller (NVMe)"
		}
		return "Mass storage controller"
	case 0x02:
		switch sub {
		case 0x00:
			return "Ethernet controller"
		case 0x80:
			return "Network controller (WiFi)"
		}
		return "Network controller"
	case 0x03:
		switch sub {
		case 0x00:
			return "VGA compatible controller (GPU)"
		case 0x02:
			return "3D controller (GPU)"
		case 0x80:
			return "Display controller"
		}
		return "Display controller"
	case 0x04:
		switch sub {
		case 0x00:
			return "Video device"
		case 0x01:
			return "Audio device"
		case 0x03:
			return "Audio device"
		}
		return "Multimedia controller"
	case 0x06:
		return "PCI bridge"
	case 0x07:
		return "Communication controller"
	case 0x08:
		return "System peripheral"
	case 0x09:
		return "Input device controller"
	case 0x0c:
		switch sub {
		case 0x03:
			if progIF == 0x30 {
				return "USB controller (xHCI)"
			}
			return "USB controller"
		}
		return "Serial bus controller"
	case 0x0d:
		return "Wireless controller"
	case 0x0f:
		return "Encryption controller"
	case 0x10:
		return "Signal processing controller"
	case 0x11:
		return "Processing accelerator"
	case 0x12:
		return "Processing accelerator"
	case 0x13:
		return "Non-Essential Instrumentation"
	}
	return fmt.Sprintf("PCI device (class 0x%02x%02x%02x)", base, sub, progIF)
}

func pciVendorName(id uint64) string {
	names := map[uint64]string{
		0x1002: "AMD/ATI",
		0x1022: "AMD",
		0x102b: "Matrox",
		0x1043: "ASUSTeK",
		0x10de: "NVIDIA",
		0x10ec: "Realtek",
		0x1344: "Micron",
		0x144d: "Samsung",
		0x1458: "Gigabyte",
		0x1462: "MSI",
		0x14e4: "Broadcom",
		0x15ad: "VMware",
		0x15b3: "Mellanox",
		0x15b7: "SanDisk/Western Digital",
		0x168c: "Qualcomm Atheros",
		0x1969: "Qualcomm Atheros",
		0x1987: "Phison",
		0x1a03: "ASPEED",
		0x1af4: "Red Hat (virtio)",
		0x1b21: "ASMedia",
		0x1b36: "Red Hat (QEMU)",
		0x1c5c: "SK hynix",
		0x1cc1: "ADATA",
		0x1d0f: "Amazon",
		0x2646: "Kingston",
		0x8086: "Intel",
		0x8087: "Intel",
		0x80ee: "VirtualBox",
	}
	if n, ok := names[id]; ok {
		return n
	}
	return ""
}
