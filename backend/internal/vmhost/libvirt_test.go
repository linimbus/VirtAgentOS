package vmhost

import (
	"strings"
	"testing"

	"virtagentos/internal/model"
)

func TestBuildDomainXMLISOFirstBoot(t *testing.T) {
	base := DomainSpec{
		Name: "iso-vm", UUID: "11111111-1111-1111-1111-111111111111",
		VCPUs: 1, MemoryMiB: 512, DiskPath: "/var/lib/virtagentos/disks/x.qcow2",
		SerialLog: "/var/lib/virtagentos/serial/x.log", Accel: "qemu",
		VNCListen: "127.0.0.1", ISOPath: "/data/debian.iso", BootISO: true,
	}
	xml := BuildDomainXML(base)
	if !strings.Contains(xml, "<boot dev='cdrom'/>") || !strings.Contains(xml, "<boot dev='hd'/>") {
		t.Fatalf("missing cdrom-first boot order:\n%s", xml)
	}
	if strings.Index(xml, "<boot dev='cdrom'/>") > strings.Index(xml, "<boot dev='hd'/>") {
		t.Fatalf("cdrom must come before hd on first ISO boot:\n%s", xml)
	}
	if !strings.Contains(xml, "device='cdrom'") || !strings.Contains(xml, "<source file='/data/debian.iso'/>") {
		t.Fatalf("missing cdrom device/source:\n%s", xml)
	}
	if !strings.Contains(xml, "<target dev='sda' bus='sata'/>") {
		t.Fatalf("missing sata cdrom target:\n%s", xml)
	}

	diskFirst := base
	diskFirst.BootISO = false
	xml2 := BuildDomainXML(diskFirst)
	if strings.Index(xml2, "<boot dev='hd'/>") > strings.Index(xml2, "<boot dev='cdrom'/>") {
		t.Fatalf("hd must come before cdrom after first ISO boot:\n%s", xml2)
	}
	if !strings.Contains(xml2, "device='cdrom'") {
		t.Fatalf("cdrom should still be attached before eject:\n%s", xml2)
	}

	noISO := base
	noISO.ISOPath = ""
	noISO.BootISO = false
	xml3 := BuildDomainXML(noISO)
	if strings.Contains(xml3, "device='cdrom'") {
		t.Fatalf("unexpected cdrom without ISO:\n%s", xml3)
	}
	if strings.Count(xml3, "<boot dev=") != 1 {
		t.Fatalf("disk-only VM should have a single boot entry:\n%s", xml3)
	}
}

func TestBuildDomainXMLPCIHostdev(t *testing.T) {
	spec := DomainSpec{
		Name: "pci-vm", UUID: "22222222-2222-2222-2222-222222222222",
		VCPUs: 2, MemoryMiB: 1024, DiskPath: "/var/lib/virtagentos/disks/x.qcow2",
		SerialLog: "/var/lib/virtagentos/serial/x.log", Accel: "qemu",
		VNCListen:  "127.0.0.1",
		PCIDevices: []string{"0000:01:00.0", "0000:02:00.1"},
	}
	xml := BuildDomainXML(spec)
	if strings.Count(xml, "<hostdev mode='subsystem' type='pci' managed='yes'>") != 2 {
		t.Fatalf("expected two PCI hostdev entries:\n%s", xml)
	}
	for _, want := range []string{
		"<address domain='0x0000' bus='0x01' slot='0x00' function='0x0'/>",
		"<address domain='0x0000' bus='0x02' slot='0x00' function='0x1'/>",
	} {
		if !strings.Contains(xml, want) {
			t.Fatalf("missing hostdev address %q:\n%s", want, xml)
		}
	}
	withInvalid := spec
	withInvalid.PCIDevices = []string{"not-a-pci-address"}
	if strings.Contains(BuildDomainXML(withInvalid), "<hostdev") {
		t.Fatalf("invalid PCI address should be skipped in XML")
	}
}

func TestBuildDomainXMLAdvancedP0P1(t *testing.T) {
	spec := DomainSpec{
		Name: "adv", UUID: "33333333-3333-3333-3333-333333333333",
		VCPUs: 4, MemoryMiB: 1024, MaxMemoryMiB: 2048,
		SerialLog: "/var/lib/virtagentos/serial/adv.log", Accel: "kvm",
		VNCListen: "127.0.0.1", VNCPort: 5911, VNCPassword: "pass1234",
		Firmware: "uefi", LoaderPath: "/usr/share/OVMF/OVMF_CODE_4M.fd",
		NVRAMPath: "/var/lib/virtagentos/nvram/adv_VARS.fd", NVRAMTemplate: "/usr/share/OVMF/OVMF_VARS_4M.fd",
		CPUMode: "custom", CPUModel: "Skylake-Server", CPUSockets: 1, CPUCores: 2, CPUThreads: 2,
		BootOrder: []string{"network", "hd", "cdrom"}, BootMenu: true,
		VideoModel: "qxl", VideoMemoryKB: 32768, VideoHeads: 2,
		USBEnabled: true, InputTablet: true,
		USBDevices:   []model.USBDevice{{VendorID: "046d", ProductID: "c52b"}},
		CloudInitISO: "/var/lib/virtagentos/cloudinit/x/seed.iso",
		ISOPath:      "/data/install.iso", BootISO: true,
		Disks: []model.VMDisk{
			{Path: "/d1.qcow2", TargetDev: "vda", SizeGiB: 10, Format: "qcow2", Bus: "virtio", Cache: "writeback", IO: "threads", Discard: "unmap"},
			{Path: "/d2.qcow2", TargetDev: "sdc", SizeGiB: 20, Format: "qcow2", Bus: "scsi", Cache: "none", Readonly: true},
			{Path: "/d3.raw", TargetDev: "sdd", SizeGiB: 5, Format: "raw", Bus: "sata"},
		},
		NICs: []model.VMNIC{
			{Network: "va-br0", Model: "virtio", MAC: "52:54:00:11:22:33", TapName: "tapadv0001"},
			{Network: "va-br0", Model: "e1000", MAC: "52:54:00:11:22:44", TapName: "tapadv0002"},
		},
	}
	xml := BuildDomainXML(spec)
	for _, want := range []string{
		"<domain type='kvm'>",
		"<memory unit='MiB'>2048</memory>",
		"<currentMemory unit='MiB'>1024</currentMemory>",
		"<vcpu placement='static'>4</vcpu>",
		"<loader readonly='yes' type='pflash'>/usr/share/OVMF/OVMF_CODE_4M.fd</loader>",
		"<nvram template='/usr/share/OVMF/OVMF_VARS_4M.fd'>/var/lib/virtagentos/nvram/adv_VARS.fd</nvram>",
		"<cpu mode='custom' check='none'>",
		"<model fallback='allow'>Skylake-Server</model>",
		"<topology sockets='1' cores='2' threads='2'/>",
		"<boot dev='network'/>",
		"<boot dev='hd'/>",
		"<boot dev='cdrom'/>",
		"<bootmenu enable='yes'/>",
		"<graphics type='vnc' port='5911' autoport='no' listen='127.0.0.1' passwd='pass1234'/>",
		"<model type='qxl' ram='32768' vram='32768' vgamem='16384' heads='2' primary='yes'/>",
		"<controller type='usb' index='0' model='qemu-xhci' ports='15'/>",
		"<input type='tablet' bus='usb'/>",
		"<vendor id='0x046d'/>",
		"<product id='0xc52b'/>",
		"<driver name='qemu' type='qcow2' cache='writeback' io='threads' discard='unmap'/>",
		"<target dev='vda' bus='virtio'/>",
		"<target dev='sdc' bus='scsi'/>",
		"<target dev='sdd' bus='sata'/>",
		"<target dev='sda' bus='sata'/>",
		"<target dev='sdb' bus='sata'/>",
		"model type='e1000'",
		"<source file='/var/lib/virtagentos/cloudinit/x/seed.iso'/>",
		"<readonly/>",
	} {
		if !strings.Contains(xml, want) {
			t.Fatalf("missing %q in XML:\n%s", want, xml)
		}
	}
	if strings.Count(xml, "<interface type='ethernet'>") != 2 {
		t.Fatalf("expected two interfaces:\n%s", xml)
	}
	// Default video config remains virtio with 1 head.
	def := DomainSpec{Name: "d", UUID: "44444444-4444-4444-4444-444444444444", VCPUs: 1, MemoryMiB: 512, SerialLog: "/s.log", Accel: "qemu"}
	defXML := BuildDomainXML(def)
	if !strings.Contains(defXML, "<model type='virtio' heads='1' primary='yes'/>") {
		t.Fatalf("default video model mismatch:\n%s", defXML)
	}
}

func TestDiskTargetDevs(t *testing.T) {
	disks := []model.VMDisk{
		{Bus: "virtio"}, {Bus: "virtio"}, {Bus: "scsi"}, {Bus: "sata"}, {Bus: "ide"},
		{Path: "/x", TargetDev: "vdz", Bus: "virtio"},
	}
	got := DiskTargetDevs(disks)
	want := []string{"vda", "vdb", "sdc", "sdd", "hda", "vdz"}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("DiskTargetDevs = %v, want %v", got, want)
		}
	}
}
