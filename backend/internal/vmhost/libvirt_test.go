package vmhost

import (
	"strings"
	"testing"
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
