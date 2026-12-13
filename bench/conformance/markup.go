package main

import (
	"regexp"
	"strings"
)

// An expected diagnostic is one the markup of a test marks:
// <!NAME!>element<!>, or <!NAME1, NAME2("arguments")!>element<!> for
// several, as compiler/testData/diagnostics/ReadMe.md describes.
type expected struct {
	name string
	line int    // of the element's start, counting from 1
	text string // the element, without the markup inside it
	// imported is, for an UNRESOLVED_IMPORT, the import's path up to
	// the element: kotlin.math of import kotlin.math.*.
	imported string
}

// stripMarkup removes the diagnostic markup from src, which keeps its
// lines, and returns the diagnostics it marks.
func stripMarkup(src string) (string, []expected) {
	var sb strings.Builder
	var es []expected
	// The open elements: where each starts in sb, and its diagnostics'
	// indexes in es.
	type open struct{ start, first, end int }
	var opens []open
	line := 1
	for i := 0; i < len(src); {
		if strings.HasPrefix(src[i:], "<!>") {
			if n := len(opens); n > 0 {
				o := opens[n-1]
				opens = opens[:n-1]
				for j := o.first; j < o.end; j++ {
					es[j].text = sb.String()[o.start:]
				}
			}
			i += 3
			continue
		}
		if strings.HasPrefix(src[i:], "<!") {
			if names, n := parseOpenTag(src[i:]); n > 0 {
				first := len(es)
				for _, name := range names {
					es = append(es, expected{name: name, line: line})
				}
				opens = append(opens, open{sb.Len(), first, len(es)})
				i += n
				continue
			}
		}
		if src[i] == '\n' {
			line++
		}
		sb.WriteByte(src[i])
		i++
	}
	return sb.String(), es
}

// parseOpenTag parses an opening tag at the start of s, <!NAME, ...!>,
// and returns its names and length, or a length of 0 if s doesn't start
// with one. A name can have arguments in parentheses, which can quote
// strings, and a {qualifier} after it.
func parseOpenTag(s string) ([]string, int) {
	i := 2
	var names []string
	for {
		for i < len(s) && s[i] == ' ' {
			i++
		}
		start := i
		for i < len(s) && (s[i] >= 'A' && s[i] <= 'Z' || s[i] >= '0' && s[i] <= '9' || s[i] == '_') {
			i++
		}
		if i == start || s[start] < 'A' || s[start] > 'Z' {
			return nil, 0
		}
		name := s[start:i]
		if i < len(s) && s[i] == '{' {
			end := strings.IndexByte(s[i:], '}')
			if end < 0 {
				return nil, 0
			}
			if s[i:i+end+1] == "{METADATA}" {
				// Reported by the metadata compilation of a
				// multiplatform test's common modules alone, not by the
				// JVM one, which is the one compiled.
				name = ""
			}
			i += end + 1
		}
		if name != "" {
			names = append(names, name)
		}
		if i < len(s) && s[i] == '(' {
			end := closeParen(s[i:])
			if end < 0 {
				return nil, 0
			}
			i += end + 1
		}
		for i < len(s) && s[i] == ' ' {
			i++
		}
		switch {
		case strings.HasPrefix(s[i:], "!>"):
			return names, i + 2
		case i < len(s) && s[i] == ',':
			i++
		default:
			return nil, 0
		}
	}
}

// closeParen returns the index of the parenthesis that closes the one at
// the start of s, skipping quoted strings, or -1. It doesn't go past the
// line.
func closeParen(s string) int {
	depth := 0
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case '"':
			for i++; i < len(s) && s[i] != '"'; i++ {
				if s[i] == '\\' {
					i++
				}
			}
		case '(':
			depth++
		case ')':
			depth--
			if depth == 0 {
				return i
			}
		case '\n':
			return -1
		}
	}
	return -1
}

// unsafeAnyCallRE matches a call of hashCode() or toString() that the
// markup expects to be an UNSAFE_CALL, or to be on a receiver that is a
// SMARTCAST_IMPOSSIBLE.
var unsafeAnyCallRE = regexp.MustCompile(`(<![^!>]*\bUNSAFE_CALL\b[^!>]*!>\.<!>|<![^!>]*\bSMARTCAST_IMPOSSIBLE\b[^!>]*!>[\w.]+<!>\.)(hashCode|toString)\(\)`)

// unsafeAnyRefRE matches a bound reference to hashCode or toString that
// the markup expects to be an UNSAFE_CALLABLE_REFERENCE.
var unsafeAnyRefRE = regexp.MustCompile(`(::<![^!>]*\bUNSAFE_CALLABLE_REFERENCE\b[^!>]*!>)(hashCode|toString)<!>`)

// nonNullAnyCalls returns src, a test's file that the markup expects
// x.hashCode() or x.toString() of a nullable x to be an UNSAFE_CALL in,
// or an x that can't be smart cast to non-null a SMARTCAST_IMPOSSIBLE,
// with those calls made to extensions of Any that it declares. Without
// WITH_STDLIB, kotlinc's test infrastructure has a minimal standard
// library, without the extensions of Any? of those names that the full
// one, which both compilers get (see runOne), has: kotlinc reports the
// call of the member, and kc, with these, the call of the extension, on
// a value that isn't smart cast to non-null. The same goes for a bound
// reference, x::hashCode, the markup expects to be an
// UNSAFE_CALLABLE_REFERENCE. The declarations go after
// the last line, which keeps the lines of the markup.
func nonNullAnyCalls(src string) string {
	used := map[string]bool{}
	src = unsafeAnyCallRE.ReplaceAllStringFunc(src, func(m string) string {
		sub := unsafeAnyCallRE.FindStringSubmatch(m)
		used[sub[2]] = true
		return sub[1] + "kcNonNull_" + sub[2] + "()"
	})
	src = unsafeAnyRefRE.ReplaceAllStringFunc(src, func(m string) string {
		sub := unsafeAnyRefRE.FindStringSubmatch(m)
		used[sub[2]] = true
		return sub[1] + "kcNonNull_" + sub[2] + "<!>"
	})
	if used["hashCode"] {
		src += "\nprivate fun Any.kcNonNull_hashCode(): Int = hashCode()\n"
	}
	if used["toString"] {
		src += "\nprivate fun Any.kcNonNull_toString(): String = toString()\n"
	}
	return src
}
