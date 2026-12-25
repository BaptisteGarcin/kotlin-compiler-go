package langfeat

import (
	"fmt"
	"strconv"
	"strings"
)

// Version is a language version of Kotlin, 100 times its major and its
// minor version: 205 is 2.5. The zero Version is Latest.
type Version int

const (
	// Latest is the language version of the Kotlin kc follows.
	Latest Version = 205
	// First is the oldest language version kc compiles for. kotlinc 2.5
	// has no language version before firstOfKotlinc; for those, kc writes
	// what kotlinc 2.0 and 2.1 wrote, which those compilers can read.
	First          Version = 200
	firstOfKotlinc Version = 202
	// firstNonDeprecated is the oldest one kotlinc 2.5 doesn't warn of.
	firstNonDeprecated Version = 203
	// lastKnown is the latest one kotlinc 2.5 knows.
	lastKnown Version = 207
)

// or returns v, or Latest for 0.
func (v Version) or() Version {
	if v == 0 {
		return Latest
	}
	return v
}

func (v Version) String() string { v = v.or(); return fmt.Sprintf("%d.%d", v/100, v%100) }

// Metadata is the metadata version of the classes written at v.
func (v Version) Metadata() []int { v = v.or(); return []int{int(v / 100), int(v % 100), 0} }

// has reports whether a feature on since version since, or 0 if none, is
// on at v.
func (v Version) has(since Version) bool { return since != 0 && since <= v.or() }

// Has reports whether the feature kotlinc names name is on by default at v.
func (v Version) Has(name string) bool { return v.has(kotlin25[name]) }

// ParseVersion parses the value of -language-version: a version from
// First to Latest. It returns kotlinc's warning for a deprecated version.
func ParseVersion(s string) (v Version, warning string, err error) {
	if major, minor, ok := strings.Cut(s, "."); ok {
		v = version(major, minor)
	}
	if s == "1.9" {
		return 0, "", fmt.Errorf("Language version 1.9 is no longer supported; use version %s or greater instead.", First)
	}
	if v < First || v > lastKnown || v.String() != s {
		var known []string
		for k := First; k <= lastKnown; k++ {
			known = append(known, k.String())
		}
		return 0, "", fmt.Errorf("Unknown language version: %s\nSupported language versions: %s", s, strings.Join(known, ", "))
	}
	if v > Latest {
		return 0, "", fmt.Errorf("-language-version %s: kc doesn't support a language version later than %s", s, Latest)
	}
	if v < firstNonDeprecated {
		warning = fmt.Sprintf("Language version %s is deprecated and its support will be removed in a future version of Kotlin. Update the version to %s.", s, firstNonDeprecated)
	}
	return v, warning, nil
}

// atoi is strconv.Atoi, or -1000 for what isn't a number.
func atoi(s string) int {
	n, err := strconv.Atoi(s)
	if err != nil {
		return -1000
	}
	return n
}
