package util

import (
	"crypto/rand"
	"fmt"
	"math/big"
	"regexp"
	"strconv"
	"strings"
)

// NewUUID returns a random RFC 4122 version 4 UUID.
func NewUUID() string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		panic(err)
	}
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
}

// NewShortID returns a compact random identifier for tasks and events.
func NewShortID(prefix string) string {
	b := make([]byte, 6)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	const hexdigits = "0123456789abcdef"
	out := make([]byte, len(b)*2)
	for i, v := range b {
		out[i*2] = hexdigits[v>>4]
		out[i*2+1] = hexdigits[v&0x0f]
	}
	if prefix == "" {
		return string(out)
	}
	return prefix + "-" + string(out)
}

// RandomVMMAC returns a locally administered MAC address in libvirt's 52:54:00 range.
func RandomVMMAC() string {
	b := make([]byte, 3)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return fmt.Sprintf("52:54:00:%02x:%02x:%02x", b[0], b[1], b[2])
}

var vmNameRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]{0,62}$`)
var bridgeNameRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]{0,14}$`)

func ValidVMName(name string) bool     { return vmNameRe.MatchString(name) }
func ValidBridgeName(n string) bool    { return bridgeNameRe.MatchString(n) }

// ParseSizeGiB parses sizes like "5G", "512M", "1T" or plain GiB numbers.
func ParseSizeGiB(s string) (int, error) {
	s = strings.TrimSpace(strings.ToUpper(s))
	if s == "" {
		return 0, fmt.Errorf("empty size")
	}
	mult := int64(1)
	switch {
	case strings.HasSuffix(s, "GIB"):
		s = strings.TrimSuffix(s, "GIB")
	case strings.HasSuffix(s, "G"):
		s = strings.TrimSuffix(s, "G")
	case strings.HasSuffix(s, "MIB"):
		s = strings.TrimSuffix(s, "MIB")
		mult = 1
		// count in GiB below via bytes
	case strings.HasSuffix(s, "M"):
		s = strings.TrimSuffix(s, "M")
		v, err := strconv.ParseFloat(s, 64)
		if err != nil || v <= 0 {
			return 0, fmt.Errorf("invalid size %q", s+"M")
		}
		gib := int((v*1024*1024 + 1024*1024*1024 - 1) / (1024 * 1024 * 1024))
		if gib < 1 {
			gib = 1
		}
		return gib, nil
	}
	v, err := strconv.ParseInt(s, 10, 64)
	if err != nil || v <= 0 {
		return 0, fmt.Errorf("invalid size")
	}
	gib := v * mult
	if gib > 1<<30 {
		return 0, fmt.Errorf("size too large")
	}
	return int(gib), nil
}

// HumanBytes renders a byte count in IEC units.
func HumanBytes(n int64) string {
	if n < 0 {
		return "-" + HumanBytes(-n)
	}
	const unit = 1024
	if n < unit {
		return fmt.Sprintf("%d B", n)
	}
	div, exp := int64(unit), 0
	for v := n / unit; v >= unit; v /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.1f %ciB", float64(n)/float64(div), "KMGTPE"[exp])
}

// RandInt returns a random int in [min,max].
func RandInt(min, max int) int {
	if max <= min {
		return min
	}
	n, err := rand.Int(rand.Reader, big.NewInt(int64(max-min+1)))
	if err != nil {
		return min
	}
	return min + int(n.Int64())
}
