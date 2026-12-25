package codegen

import (
	"fmt"
	"regexp"
	"strings"

	"github.com/barteo/kotlin-compiler-go/internal/types"
)

// StabilityPattern is a line of a stability configuration file, which
// Compose's compiler plugin takes with stabilityConfigurationPath: the
// classes whose names it matches, and those whose direct supertypes' it
// does, are stable, if the type arguments in its mask are.
type StabilityPattern struct {
	any  bool   // **, which every name matches
	key  string // what is before the first wildcard
	rest *regexp.Regexp
	mask int
}

// stabilityPattern is what a pattern can be, as the plugin's
// FqNameMatcher.validPatternMatcher.
var stabilityPattern = regexp.MustCompile(`^(?:((\w+\*{0,2}|\*{1,2})\.)*((\w+(<?(?P<genericmask>([*|_],)*[*|_])>)+)|(\w+\*{0,2}|\*{1,2})))$`)

// ParseStabilityConfig reads a stability configuration file's text.
func ParseStabilityConfig(text string) ([]StabilityPattern, error) {
	var ps []StabilityPattern
	for i, line := range strings.Split(text, "\n") {
		l := strings.TrimSpace(line)
		if l == "" || strings.HasPrefix(l, "//") {
			continue
		}
		msg := ""
		if strings.Contains(l, "//") {
			msg = "Comments are only supported at the start of a line."
		} else if p, ok := newStabilityPattern(l); ok {
			ps = append(ps, p)
			continue
		} else {
			msg = l + " is not a valid pattern"
		}
		return nil, fmt.Errorf("Error parsing stability configuration file on line %d.\n%s\n%s", i, msg, strings.TrimRight(line, "\r"))
	}
	return ps, nil
}

func newStabilityPattern(s string) (StabilityPattern, bool) {
	m := stabilityPattern.FindStringSubmatch(s)
	if m == nil {
		return StabilityPattern{}, false
	}
	p := StabilityPattern{any: s == "**", mask: -1}
	if g := m[stabilityPattern.SubexpIndex("genericmask")]; g != "" {
		p.mask = 0
		for i, a := range strings.Split(g, ",") {
			if a == "*" {
				p.mask |= 1 << i
			}
		}
	}
	name, _, _ := strings.Cut(s, "<")
	var rest strings.Builder
	p.key = name
	if i := strings.IndexByte(name, '*'); i >= 0 {
		p.key = name[:i]
		for i := i; i < len(name); i++ {
			switch {
			case strings.HasPrefix(name[i:], "**"):
				rest.WriteString(`[\w.]+`)
				i++
			case name[i] == '*':
				rest.WriteString(`\w+`)
			default:
				rest.WriteString(regexp.QuoteMeta(name[i : i+1]))
			}
		}
		p.rest = regexp.MustCompile("^(?:" + rest.String() + ")$")
	}
	return p, true
}

func (p *StabilityPattern) matches(name string) bool {
	switch {
	case p.any:
		return true
	case p.rest == nil:
		return name == p.key
	}
	rest, ok := strings.CutPrefix(name, p.key)
	return ok && p.rest.MatchString(rest)
}

// configuredMask returns the mask of the first pattern that matches name:
// the plugin looks for those of the shortest keys first.
func configuredMask(ps []StabilityPattern, name string) (mask int, ok bool) {
	var best *StabilityPattern
	for i := range ps {
		if p := &ps[i]; (best == nil || len(p.key) < len(best.key)) && p.matches(name) {
			best = p
		}
	}
	if best == nil {
		return 0, false
	}
	return best.mask, true
}

// configuredStable reports whether the stability configuration makes
// class c stable, and the mask of the type parameters it depends on.
func (g *gen) configuredStable(c *types.ClassSym) (mask int, ok bool) {
	ps := g.shared.opts.StableTypes
	if len(ps) == 0 {
		return 0, false
	}
	if mask, ok := configuredMask(ps, qualifiedKotlinName(c)); ok {
		return mask, true
	}
	supers := c.Interfaces
	if c.Super != nil && c.Super.Name != "java/lang/Object" {
		supers = append([]*types.ClassSym{c.Super}, supers...)
	}
	if len(supers) == 0 {
		_, ok := configuredMask(ps, "kotlin.Any")
		return 0, ok
	}
	for _, s := range supers {
		if _, ok := configuredMask(ps, qualifiedKotlinName(s)); ok {
			return 0, true
		}
	}
	return 0, false
}

// qualifiedKotlinName is the qualified name of class c in Kotlin code.
func qualifiedKotlinName(c *types.ClassSym) string {
	switch {
	case c.KotlinName != "":
		return strings.ReplaceAll(c.KotlinName, "/", ".")
	case c.Array:
		name, _, _ := strings.Cut(c.DisplayName(), "<")
		return "kotlin." + name
	}
	return strings.NewReplacer("/", ".", "$", ".").Replace(c.Name)
}
