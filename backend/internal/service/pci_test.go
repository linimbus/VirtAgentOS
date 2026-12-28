package service

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeFakePCIDevice(t *testing.T, root, name, vendor, device, class, driver string, group int, bootVGA bool) {
	t.Helper()
	dir := filepath.Join(root, name)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	writes := map[string]string{
		"vendor": vendor,
		"device": device,
		"class":  class,
	}
	for file, content := range writes {
		if err := os.WriteFile(filepath.Join(dir, file), []byte(content+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if bootVGA {
		if err := os.WriteFile(filepath.Join(dir, "boot_vga"), []byte("1\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if group > 0 {
		if err := os.Symlink(filepath.Join("/sys/kernel/iommu_groups", itoa(group)), filepath.Join(dir, "iommu_group")); err != nil {
			t.Fatal(err)
		}
	}
	if driver != "" {
		if err := os.Symlink(filepath.Join("/sys/bus/pci/drivers", driver), filepath.Join(dir, "driver")); err != nil {
			t.Fatal(err)
		}
	}
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	digits := ""
	for n > 0 {
		digits = string(rune('0'+n%10)) + digits
		n /= 10
	}
	return digits
}

func TestPCIServiceListAndValidate(t *testing.T) {
	root := t.TempDir()
	writeFakePCIDevice(t, root, "0000:01:00.0", "0x10de", "0x2204", "0x030000", "nvidia", 12, true)
	writeFakePCIDevice(t, root, "0000:02:00.0", "0x8086", "0x15b8", "0x020000", "vfio-pci", 13, false)
	writeFakePCIDevice(t, root, "0000:03:00.0", "0x144d", "0xa80a", "0x010802", "nvme", 14, false)
	// PCI bridges are filtered out of passthrough candidates.
	writeFakePCIDevice(t, root, "0000:00:1c.0", "0x8086", "0xa33d", "0x060400", "pcieport", 1, false)

	vfio := filepath.Join(t.TempDir(), "vfio")
	if err := os.WriteFile(vfio, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	svc := NewPCIServiceWithRoot(root, vfio)
	devices, err := svc.List()
	if err != nil {
		t.Fatal(err)
	}
	if len(devices) != 3 {
		t.Fatalf("got %d devices, want 3: %+v", len(devices), devices)
	}
	if devices[0].Address != "0000:01:00.0" || !strings.Contains(devices[0].ClassName, "GPU") ||
		devices[0].VendorName != "NVIDIA" || devices[0].Driver != "nvidia" || devices[0].IOMMUGroup != 12 || !devices[0].BootVGA {
		t.Fatalf("unexpected GPU device: %+v", devices[0])
	}
	if devices[1].Address != "0000:02:00.0" || !strings.Contains(devices[1].ClassName, "Ethernet") || devices[1].Driver != "vfio-pci" {
		t.Fatalf("unexpected NIC device: %+v", devices[1])
	}
	if devices[2].Address != "0000:03:00.0" || !strings.Contains(devices[2].ClassName, "NVMe") {
		t.Fatalf("unexpected NVMe device: %+v", devices[2])
	}
	info, err := svc.Info()
	if err != nil {
		t.Fatal(err)
	}
	if !info.IOMMUEnabled || !info.VFIOAvailable || len(info.Devices) != 3 {
		t.Fatalf("unexpected pci info: %+v", info)
	}

	got, err := svc.Validate([]string{"01:00.0", "0000:03:00.0"})
	if err != nil || len(got) != 2 || got[0] != "0000:01:00.0" || got[1] != "0000:03:00.0" {
		t.Fatalf("Validate got=%v err=%v", got, err)
	}
	if _, err := svc.Validate([]string{"0000:01:00.0", "01:00.0"}); err == nil || !strings.Contains(err.Error(), "重复") {
		t.Fatalf("duplicate validation err=%v", err)
	}
	if _, err := svc.Validate([]string{"0000:09:00.0"}); err == nil || !strings.Contains(err.Error(), "不存在") {
		t.Fatalf("missing device validation err=%v", err)
	}
	if _, err := svc.Validate([]string{"0000:00:1c.0"}); err == nil {
		t.Fatalf("bridge should not be accepted for passthrough")
	}
	if _, err := svc.Validate([]string{"bad"}); err == nil {
		t.Fatalf("invalid address should fail")
	}
}

func TestPCIServiceMissingSysfs(t *testing.T) {
	svc := NewPCIServiceWithRoot(filepath.Join(t.TempDir(), "missing"), "")
	info, err := svc.Info()
	if err != nil {
		t.Fatalf("missing sysfs should return empty info, err=%v", err)
	}
	if len(info.Devices) != 0 || info.IOMMUEnabled || info.VFIOAvailable {
		t.Fatalf("unexpected info for missing sysfs: %+v", info)
	}
}
