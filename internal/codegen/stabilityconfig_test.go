package codegen

import (
	"strings"
	"testing"
)

func TestStabilityConfig(t *testing.T) {
	ps, err := ParseStabilityConfig("// a comment\n\njava.time.Instant\r\n  com.a.*\ncom.b.**\ncom.c.Box<*,_>\ncom.d.*.Pre*\n")
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name string
		mask int
		ok   bool
	}{
		{"java.time.Instant", -1, true},
		{"java.time.InstantSource", 0, false},
		{"com.a.X", -1, true},
		{"com.a.b.X", 0, false},
		{"com.b.X", -1, true},
		{"com.b.c.X", -1, true},
		{"com.c.Box", 1, true},
		{"com.d.e.Prefix", -1, true},
		{"com.d.e.f.Prefix", 0, false},
	} {
		if mask, ok := configuredMask(ps, tc.name); mask != tc.mask || ok != tc.ok {
			t.Errorf("%s: got %d, %t, want %d, %t", tc.name, mask, ok, tc.mask, tc.ok)
		}
	}
	for text, want := range map[string]string{
		"a.B // no":  "Comments are only supported at the start of a line.",
		"a.B\na-b.C": "on line 1.\na-b.C is not a valid pattern",
	} {
		if _, err := ParseStabilityConfig(text); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%q: got error %v, want one with %q", text, err, want)
		}
	}
}
