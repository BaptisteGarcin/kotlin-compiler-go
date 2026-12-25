package classfile

import (
	"strings"
	"unicode/utf16"
	"unicode/utf8"
)

// The compiler keeps Kotlin strings as UTF-8. A Java string may hold a
// surrogate alone, "\uD83D", which UTF-8 can't: it is kept as the three
// bytes UTF-8's scheme would give it (WTF-8), the ones a class file has.
// The functions below read such strings.

// nextRune returns the character at s[i:], a lone surrogate too, and its
// length in bytes.
func nextRune(s string, i int) (rune, int) {
	r, n := utf8.DecodeRuneInString(s[i:])
	if r == utf8.RuneError && n == 1 && s[i] == 0xED && i+2 < len(s) && s[i+1]&0xE0 == 0xA0 && s[i+2]&0xC0 == 0x80 {
		return 0xD000 | rune(s[i+1]&0x3F)<<6 | rune(s[i+2]&0x3F), 3
	}
	return r, n
}

// Units returns the UTF-16 units of s, the chars of the Java string.
func Units(s string) []uint16 {
	units := make([]uint16, 0, len(s))
	for i := 0; i < len(s); {
		r, n := nextRune(s, i)
		if r > 0xFFFF {
			units = utf16.AppendRune(units, r)
		} else {
			units = append(units, uint16(r))
		}
		i += n
	}
	return units
}

// AppendChar appends char r to b, a surrogate too.
func AppendChar(b []byte, r rune) []byte {
	if utf16.IsSurrogate(r) {
		return append(b, 0xED, byte(0x80|(r>>6)&0x3F), byte(0x80|r&0x3F))
	}
	return utf8.AppendRune(b, r)
}

// JoinSurrogates returns s with the pairs of surrogates written one after
// the other, "\uD83D\uDE00", as the characters they stand for.
func JoinSurrogates(s string) string {
	if strings.IndexByte(s, 0xED) < 0 || utf8.ValidString(s) {
		return s
	}
	return StringOfUnits(Units(s))
}

// StringOfUnits is the string of the UTF-16 units u.
func StringOfUnits(u []uint16) string {
	b := make([]byte, 0, len(u))
	for i := 0; i < len(u); i++ {
		r := rune(u[i])
		if i+1 < len(u) {
			if d := utf16.DecodeRune(r, rune(u[i+1])); d != utf8.RuneError {
				r = d
				i++
			}
		}
		b = AppendChar(b, r)
	}
	return string(b)
}
