package util

import "testing"

func TestPCIAddressParseNormalize(t *testing.T) {
	cases := map[string]string{
		"0000:01:00.0":   "0000:01:00.0",
		"01:00.0":        "0000:01:00.0",
		"0000:AF:1F.7":   "0000:af:1f.7",
		" 0000:00:02.0 ": "0000:00:02.0",
	}
	for in, want := range cases {
		got, err := NormalizePCIAddress(in)
		if err != nil || got != want {
			t.Errorf("NormalizePCIAddress(%q)=(%q,%v), want %q", in, got, err, want)
		}
	}
	bad := []string{"", "01:00", "0000:00:20.0", "0000:01:00.8", "eth0", "0000:01:00.0/24"}
	for _, in := range bad {
		if _, err := NormalizePCIAddress(in); err == nil {
			t.Errorf("NormalizePCIAddress(%q) expected error", in)
		}
	}
	a, err := ParsePCIAddress("0000:02:1a.3")
	if err != nil {
		t.Fatal(err)
	}
	if a.Domain != 0 || a.Bus != 2 || a.Slot != 0x1a || a.Function != 3 || a.String() != "0000:02:1a.3" {
		t.Fatalf("unexpected parsed address: %+v", a)
	}
}
