package service

import (
	"os"
	"os/exec"
	"strings"
	"testing"

	"virtagentos/internal/config"
	"virtagentos/internal/model"
)

func TestCPUValidation(t *testing.T) {
	mode, modelName, err := validateCPUConfig("", "", 0, 0, 0, 2)
	if err != nil || mode != "" || modelName != "" {
		t.Fatalf("defaults: %q %q %v", mode, modelName, err)
	}
	mode, modelName, err = validateCPUConfig("", "Skylake-Server", 1, 2, 2, 4)
	if err != nil || mode != "custom" || modelName != "Skylake-Server" {
		t.Fatalf("implicit custom: %q %q %v", mode, modelName, err)
	}
	if _, _, err := validateCPUConfig("custom", "", 0, 0, 0, 2); err == nil {
		t.Fatal("custom mode without model should fail")
	}
	if _, _, err := validateCPUConfig("host-passthrough", "qemu64", 0, 0, 0, 2); err == nil {
		t.Fatal("host-passthrough with explicit model should fail")
	}
	if _, _, err := validateCPUConfig("custom", "qemu64", 1, 2, 1, 4); err == nil {
		t.Fatal("topology product mismatch should fail")
	}
	if _, _, err := validateCPUConfig("custom", "qemu64", 1, 2, 2, 4); err != nil {
		t.Fatalf("valid topology rejected: %v", err)
	}
}

func TestBootAndDisplayValidation(t *testing.T) {
	order, err := validateBootOrder([]string{"HD", "cdrom", "network", "hd"})
	if err != nil || strings.Join(order, ",") != "hd,cdrom,network" {
		t.Fatalf("boot order = %v, %v", order, err)
	}
	if _, err := validateBootOrder([]string{"usb"}); err == nil {
		t.Fatal("invalid boot device accepted")
	}
	if got, err := validateVNCListen("127.0.0.1"); err != nil || got != "127.0.0.1" {
		t.Fatalf("vnc listen: %q %v", got, err)
	}
	if _, err := validateVNCListen("bad host"); err == nil {
		t.Fatal("invalid vnc listen accepted")
	}
	if err := validateVNCStaticPort(5901); err != nil {
		t.Fatal(err)
	}
	if err := validateVNCStaticPort(22); err == nil {
		t.Fatal("port below 5900 accepted")
	}
	if err := validateVNCPassword("123456789"); err == nil {
		t.Fatal("9-char VNC password accepted")
	}
	vmModel, mem, heads, err := validateVideoConfig("qxl", 32768, 2)
	if err != nil || vmModel != "qxl" || mem != 32768 || heads != 2 {
		t.Fatalf("video: %q %d %d %v", vmModel, mem, heads, err)
	}
	if _, _, _, err := validateVideoConfig("bogus", 0, 1); err == nil {
		t.Fatal("invalid video model accepted")
	}
	if devs, err := normalizeUSBDevices([]model.USBDevice{{VendorID: "0X046D", ProductID: "C52B"}, {VendorID: "046d", ProductID: "c52b"}}); err != nil || len(devs) != 1 || devs[0].VendorID != "046d" {
		t.Fatalf("usb normalize: %#v %v", devs, err)
	}
	if _, err := normalizeUSBDevices([]model.USBDevice{{VendorID: "zzzz", ProductID: "c52b"}}); err == nil {
		t.Fatal("invalid USB id accepted")
	}
}

func TestCloudInitConfigAndSeed(t *testing.T) {
	ci, err := normalizeCloudInitConfig(&model.CloudInitConfig{
		Enabled: true, Username: "root", Password: "pw#1",
		SSHKeys: []string{"ssh-ed25519 AAAA test@host\n\nssh-rsa BBBB test2@host"},
	}, "My VM_1")
	if err != nil {
		t.Fatal(err)
	}
	if ci.Hostname != "my-vm-1" || len(ci.SSHKeys) != 2 {
		t.Fatalf("normalized cloud-init: %#v", ci)
	}
	if _, err := normalizeCloudInitConfig(&model.CloudInitConfig{Enabled: true, Username: "Bad User"}, "vm"); err == nil {
		t.Fatal("invalid cloud-init username accepted")
	}
	if _, err := normalizeCloudInitConfig(&model.CloudInitConfig{Enabled: true, Hostname: "bad host!"}, "vm"); err == nil {
		t.Fatal("invalid cloud-init hostname accepted")
	}
	if _, err := exec.LookPath("genisoimage"); err != nil {
		t.Skip("genisoimage not installed")
	}
	cfg := config.Config{DataDir: t.TempDir(), GenISOImage: "genisoimage"}
	s := &VMService{app: &App{Cfg: cfg}}
	vm := &model.VM{
		ID: "11111111-1111-1111-1111-111111111111", Name: "vm-seed",
		CloudInit: &model.VMCloudInit{Enabled: true, Hostname: ci.Hostname, Username: ci.Username, SSHKeys: ci.SSHKeys},
	}
	if err := s.generateCloudInitSeed(vm, "pw#1"); err != nil {
		t.Fatal(err)
	}
	if vm.CloudInit.SeedPath == "" {
		t.Fatal("seed path not recorded")
	}
	b, err := os.ReadFile(vm.CloudInit.SeedPath)
	if err != nil {
		t.Fatal(err)
	}
	txt := string(b)
	for _, want := range []string{"#cloud-config", "hostname", "my-vm-1", "ssh-ed25519 AAAA", "pw#1"} {
		if !strings.Contains(txt, want) {
			t.Fatalf("seed ISO missing %q (size=%d)", want, len(b))
		}
	}
	if _, err := os.Stat(s.cloudInitDir(vm.ID) + "/user-data"); !os.IsNotExist(err) {
		t.Fatal("plaintext user-data staging file should be removed")
	}
}

func TestDiskValidationDefaults(t *testing.T) {
	cfg := config.Config{DataDir: t.TempDir(), DefaultDiskSizeGiB: 5, MaxDiskSizeGiB: 128}
	s := &VMService{app: &App{Cfg: cfg}}
	d := model.VMDisk{SizeGiB: 10}
	if err := s.validateDiskSpec(&d, 0); err != nil {
		t.Fatal(err)
	}
	if d.Format != "qcow2" || d.Bus != "virtio" || d.Discard != "ignore" {
		t.Fatalf("defaults not applied: %#v", d)
	}
	bad := model.VMDisk{SizeGiB: 10, Bus: "nvme"}
	if err := s.validateDiskSpec(&bad, 0); err == nil {
		t.Fatal("invalid disk bus accepted")
	}
	bad = model.VMDisk{SizeGiB: 0}
	if err := s.validateDiskSpec(&bad, 0); err == nil {
		t.Fatal("zero disk size accepted")
	}
}
