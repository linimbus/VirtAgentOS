package util

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

// PCIAddress is a parsed PCI/PCIe function address.
type PCIAddress struct {
	Domain   uint16
	Bus      uint8
	Slot     uint8
	Function uint8
}

var pciAddrRe = regexp.MustCompile(`^(?:([0-9a-f]{4}):)?([0-9a-f]{2}):([0-9a-f]{2})\.([0-7])$`)

// ParsePCIAddress parses "0000:01:00.0" or shorthand "01:00.0".
func ParsePCIAddress(raw string) (PCIAddress, error) {
	s := strings.ToLower(strings.TrimSpace(raw))
	m := pciAddrRe.FindStringSubmatch(s)
	if m == nil {
		return PCIAddress{}, fmt.Errorf("无效 PCI 设备地址 %q（示例 0000:01:00.0）", raw)
	}
	domain := uint64(0)
	if m[1] != "" {
		domain, _ = strconv.ParseUint(m[1], 16, 16)
	}
	bus, _ := strconv.ParseUint(m[2], 16, 8)
	slot, _ := strconv.ParseUint(m[3], 16, 8)
	fn, _ := strconv.ParseUint(m[4], 16, 8)
	if slot > 0x1f {
		return PCIAddress{}, fmt.Errorf("无效 PCI 设备地址 %q：slot 超出范围", raw)
	}
	return PCIAddress{Domain: uint16(domain), Bus: uint8(bus), Slot: uint8(slot), Function: uint8(fn)}, nil
}

// NormalizePCIAddress returns the canonical lowercase dddd:bb:ss.f address.
func NormalizePCIAddress(raw string) (string, error) {
	a, err := ParsePCIAddress(raw)
	if err != nil {
		return "", err
	}
	return a.String(), nil
}

func (a PCIAddress) String() string {
	return fmt.Sprintf("%04x:%02x:%02x.%x", a.Domain, a.Bus, a.Slot, a.Function)
}
