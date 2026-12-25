package langfeat

import (
	"fmt"
	"regexp"
	"strings"
)

// SettingsFile is the file of a checkout of JetBrains/kotlin that declares
// the language features (enum class LanguageFeature) and the latest stable
// language version, relative to the checkout.
const SettingsFile = "core/language.version-settings/src/org/jetbrains/kotlin/config/LanguageVersionSettings.kt"

var (
	featureRE      = regexp.MustCompile(`(?m)^    ([A-Z]\w*)\(\s*(?:sinceVersion\s*=\s*)?(?:KOTLIN_(\d+)_(\d+)|(null))\b`)
	latestStableRE = regexp.MustCompile(`val LATEST_STABLE\s*=\s*KOTLIN_(\d+)_(\d+)`)
)

// ParseSettings parses the source of SettingsFile: for each language
// feature, whether it is on by default, its sinceVersion being the latest
// stable language version or earlier.
func ParseSettings(src string) (map[string]bool, error) {
	since, latest, err := ParseSince(src)
	if err != nil {
		return nil, err
	}
	on := make(map[string]bool, len(since))
	for n, v := range since {
		on[n] = v != 0 && v <= latest
	}
	return on, nil
}

// ParseSince parses the source of SettingsFile: each language feature's
// sinceVersion, 0 for one without, and the latest stable language version.
func ParseSince(src string) (since map[string]Version, latest Version, err error) {
	m := latestStableRE.FindStringSubmatch(src)
	if m == nil {
		return nil, 0, fmt.Errorf("%s: no LATEST_STABLE", SettingsFile)
	}
	latest = version(m[1], m[2])
	// The features are the enum's entries, before its first ;.
	start := strings.Index(src, "enum class LanguageFeature(")
	if start < 0 {
		return nil, 0, fmt.Errorf("%s: no enum class LanguageFeature", SettingsFile)
	}
	src = src[start:]
	if end := strings.Index(src, "\n    ;"); end >= 0 {
		src = src[:end]
	}
	since = map[string]Version{}
	for _, m := range featureRE.FindAllStringSubmatch(src, -1) {
		if since[m[1]] = 0; m[4] == "" {
			since[m[1]] = version(m[2], m[3])
		}
	}
	if len(since) == 0 {
		return nil, 0, fmt.Errorf("%s: no language features", SettingsFile)
	}
	return since, latest, nil
}

func version(major, minor string) Version {
	return Version(atoi(major)*100 + atoi(minor))
}
