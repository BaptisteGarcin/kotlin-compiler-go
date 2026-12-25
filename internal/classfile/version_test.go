package classfile

import (
	"strings"
	"testing"
)

func TestTargetMajor(t *testing.T) {
	for target, want := range map[string]uint16{"": 52, "1.8": 52, "9": 53, "11": 55, "17": 61, "25": 69, "26": 70, "27": 71, "28": 72} {
		if got, ok := TargetMajor(target); !ok || got != want {
			t.Errorf("TargetMajor(%q) = %d, %v, want %d", target, got, ok, want)
		}
	}
	for _, target := range []string{"8", "1.7", "29", "011", "17.0", "x"} {
		if _, ok := TargetMajor(target); ok {
			t.Errorf("TargetMajor(%q) accepted", target)
		}
	}
	for major, want := range map[int]string{52: "1.8", 55: "11", 65: "21"} {
		if got := TargetName(major); got != want {
			t.Errorf("TargetName(%d) = %q, want %q", major, got, want)
		}
	}
}

func TestSetMajor(t *testing.T) {
	data := NewClass(AccPublic|AccSuper, "C", "java/lang/Object").Bytes()
	if Major(data) != 52 {
		t.Fatalf("written version %d, want 52", Major(data))
	}
	out := SetMajor(data, 61)
	if Major(out) != 61 || Major(data) != 52 {
		t.Errorf("SetMajor: got %d, input now %d; want 61, input unchanged", Major(out), Major(data))
	}
	// A class file of another version, as a library's copied one, keeps it.
	if Major(SetMajor(out, 55)) != 61 {
		t.Errorf("SetMajor changed a version-61 class file")
	}
	if Major([]byte{1, 2}) != 0 {
		t.Errorf("Major of a short slice isn't 0")
	}
}

func TestLaterThan(t *testing.T) {
	for v, want := range map[string]bool{"2.5": false, "2.4": false, "1.9.20": false, "2.5.0": false, "02.5": false,
		"2.5.1": true, "2.6": true, "2.10": true, "3.0": true} {
		if got := LaterThan(v, DefaultAPIVersion); got != want {
			t.Errorf("LaterThan(%q, %s) = %v, want %v", v, DefaultAPIVersion, got, want)
		}
	}
}

// TestParseAPIVersion checks -api-version's values, as kotlinc 2.5's.
func TestParseAPIVersion(t *testing.T) {
	for _, tc := range []struct {
		v             string
		warning, fail bool
	}{
		{v: "2.5"}, {v: "2.4"}, {v: "2.3"},
		{v: "2.2", warning: true},
		{v: "2.1", fail: true}, {v: "1.9", fail: true}, // no longer supported
		{v: "2.6", fail: true}, {v: "2.7", fail: true}, // greater than the language version
		{v: "2.8", fail: true}, {v: "9.9", fail: true}, {v: "2", fail: true}, {v: "2.5.0", fail: true}, {v: "02.5", fail: true}, {v: "", fail: true},
	} {
		warning, err := ParseAPIVersion(tc.v, DefaultAPIVersion)
		if (warning != "") != tc.warning || (err != nil) != tc.fail {
			t.Errorf("ParseAPIVersion(%q) = %q, %v", tc.v, warning, err)
		}
	}
	if _, err := ParseAPIVersion("9.9", DefaultAPIVersion); err == nil || err.Error() != "Unknown API version: 9.9\nSupported API versions: 2.2, 2.3, 2.4, 2.5, 2.6, 2.7" {
		t.Errorf("ParseAPIVersion(9.9): %v", err)
	}
}

// TestKotlinSinceAt checks the deprecation @SinceKotlin and
// @DeprecatedSinceKotlin give a declaration at each API version.
func TestKotlinSinceAt(t *testing.T) {
	since := &KotlinSince{Version: "2.4"}
	if d, hidden := since.at("2.3", nil); !hidden || d == nil || d.Level != "HIDDEN" || d.Since != "2.4" {
		t.Errorf("@SinceKotlin(2.4) at 2.3: %+v, %v", d, hidden)
	}
	if d, hidden := since.at("2.4", nil); hidden || d != nil {
		t.Errorf("@SinceKotlin(2.4) at 2.4: %+v, %v", d, hidden)
	}
	if d, hidden := (&KotlinSince{Version: "2.4", WasExperimental: true}).at("2.3", nil); hidden || d != nil {
		t.Errorf("@SinceKotlin(2.4) @WasExperimental at 2.3: %+v, %v", d, hidden)
	}
	m := Member{Deprecated: &Deprecation{Level: "WARNING", Message: "m"}, Since: &KotlinSince{deprecated: true, warning: "2.2", error: "2.4", hidden: "2.5"}}
	m.Since.apply(&m.Deprecated, &m.Hidden, DefaultAPIVersion, nil)
	if !m.Hidden || m.Deprecated.Level != "HIDDEN" {
		t.Errorf("at %s: %+v, %v", DefaultAPIVersion, m.Deprecated, m.Hidden)
	}
	for api, want := range map[string]string{"2.5": "HIDDEN", "2.4": "ERROR", "2.3": "WARNING", "2.1": ""} {
		d, hidden := m.DeprecationAt(api)
		if level := ""; d != nil {
			level = d.Level
			if level != want || hidden != (want == "HIDDEN") || d.Message != "m" {
				t.Errorf("at %s: %+v, %v; want %s", api, d, hidden, want)
			}
		} else if want != "" {
			t.Errorf("at %s: no deprecation, want %s", api, want)
		}
	}
	// Without -api-version, the metadata version caps the API version,
	// as the standard library's.
	m = Member{Deprecated: &Deprecation{Level: "WARNING"}, Since: &KotlinSince{deprecated: true, error: "2.4"}}
	m.Since.apply(&m.Deprecated, &m.Hidden, DefaultAPIVersion, []int{2, 3, 0})
	if m.Deprecated.Level != "WARNING" {
		t.Errorf("at %s, metadata 2.3: %+v", DefaultAPIVersion, m.Deprecated)
	}
}

// TestKotlinVersion checks that the kotlinc release kc follows is of the
// API version it compiles against.
func TestKotlinVersion(t *testing.T) {
	if !strings.HasPrefix(KotlinVersion, DefaultAPIVersion+".") {
		t.Errorf("KotlinVersion %s is not of DefaultAPIVersion %s", KotlinVersion, DefaultAPIVersion)
	}
}
