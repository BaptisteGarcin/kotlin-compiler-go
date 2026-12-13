package codegen

import (
	"bufio"
	"bytes"
	"fmt"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/barteo/kotlin-compiler-go/internal/types"
)

// caseTests are strings whose uppercase() and lowercase() differ from
// Go's strings.ToUpper and ToLower, as Java's toUpperCase(Locale.ROOT)
// and toLowerCase(Locale.ROOT) map them (Java 21).
var caseTests = []struct{ s, upper, lower string }{
	{"abc", "ABC", "abc"},
	{"Straße", "STRASSE", "straße"},
	{"ŉ ǰ ΐ ﬀ ﬃ ﬆ և", "\u02bcN J\u030c \u0399\u0308\u0301 FF FFI ST ԵՒ", "ŉ ǰ ΐ ﬀ ﬃ ﬆ և"},
	{"ᾳ ᾼ ῼ ᾀ", "ΑΙ ΑΙ ΩΙ ἈΙ", "ᾳ ᾳ ῳ ᾀ"},
	{"İstanbul", "İSTANBUL", "i̇stanbul"},
	{"ı i", "I I", "ı i"},
	// Final sigma: at the end of a word with a cased letter before it.
	{"ΟΔΟΣ", "ΟΔΟΣ", "οδος"},
	{"ΟΔΟΣ ΣΑ Σ", "ΟΔΟΣ ΣΑ Σ", "οδος σα σ"},
	{"ΑΣ.Β", "ΑΣ.Β", "ασ.β"}, // a word, to Java's BreakIterator
	{"ΑΣ. Β", "ΑΣ. Β", "ας. β"},
	{"ΑΣΑ", "ΑΣΑ", "ασα"},
	{"Σ", "Σ", "σ"},
	{"1Σ", "1Σ", "1σ"},
	{"AΣ1", "AΣ1", "aς1"},
	{"ƛ ɤ Ᲊ", "ƛ ɤ Ᲊ", "ƛ ɤ Ᲊ"}, // Unicode 16's mappings, which Java 21 hasn't
	{"ǅ ǈ ǋ", "Ǆ Ǉ Ǌ", "ǆ ǉ ǌ"},
	{"ſ ẞ", "S ẞ", "ſ ß"},
	{"𐐨 𐐀", "𐐀 𐐀", "𐐨 𐐨"},
}

func TestCaseMapping(t *testing.T) {
	for _, tt := range caseTests {
		if got := javaUpper(tt.s); got != tt.upper {
			t.Errorf("javaUpper(%q) = %q, want %q", tt.s, got, tt.upper)
		}
		if got := javaLower(tt.s); got != tt.lower {
			t.Errorf("javaLower(%q) = %q, want %q", tt.s, got, tt.lower)
		}
	}
}

// caseDump prints, for each code point Java's Character defines whose
// String.toUpperCase(Locale.ROOT) or toLowerCase(Locale.ROOT) isn't
// itself, the code point and both, in hex; then, for each of its
// arguments, a string's code points in hex joined by _, "=" and the
// string's uppercase and lowercase.
const caseDump = `import java.util.Locale;
public class CaseDump {
  static String hex(String s) {
    StringBuilder b = new StringBuilder();
    s.codePoints().forEach(c -> b.append(b.length() > 0 ? " " : "").append(Integer.toHexString(c)));
    return b.toString();
  }
  public static void main(String[] args) {
    StringBuilder out = new StringBuilder();
    for (int cp = 0; cp <= 0x10FFFF; cp++) {
      if (cp >= 0xD800 && cp <= 0xDFFF || !Character.isDefined(cp)) continue;
      String s = new String(Character.toChars(cp));
      String u = s.toUpperCase(Locale.ROOT), l = s.toLowerCase(Locale.ROOT);
      if (!u.equals(s) || !l.equals(s)) out.append(Integer.toHexString(cp)).append(';').append(hex(u)).append(';').append(hex(l)).append('\n');
    }
    for (String h : args) {
      StringBuilder a = new StringBuilder();
      for (String c : h.split("_")) a.appendCodePoint(Integer.parseInt(c, 16));
      out.append("=;").append(hex(a.toString().toUpperCase(Locale.ROOT))).append(';').append(hex(a.toString().toLowerCase(Locale.ROOT))).append('\n');
    }
    System.out.print(out);
  }
}
`

// TestJavaCaseMapping checks javaUpper and javaLower against the
// String.toUpperCase(Locale.ROOT) and toLowerCase(Locale.ROOT) of the
// java on PATH: of every code point it defines, and of caseTests' strings.
// kc's special casing is Java 21's: a later Java's Unicode may differ.
func TestJavaCaseMapping(t *testing.T) {
	java, err := exec.LookPath("java")
	if err != nil {
		t.Skip("java not found on PATH")
	}
	if testing.Short() {
		t.Skip("short")
	}
	dir := t.TempDir()
	src := filepath.Join(dir, "CaseDump.java")
	if err := os.WriteFile(src, []byte(caseDump), 0o644); err != nil {
		t.Fatal(err)
	}
	args := []string{"-XX:-UsePerfData", "-Dfile.encoding=UTF-8", src}
	for _, tt := range caseTests {
		args = append(args, strings.ReplaceAll(hexString(tt.s), " ", "_"))
	}
	cmd := exec.Command(java, args...)
	cmd.Env = append(os.Environ(), "JAVA_TOOL_OPTIONS=", "_JAVA_OPTIONS=")
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("java: %v\n%s", err, stderr.String())
	}
	n := 0 // caseTests checked
	seen := map[rune]bool{}
	sc := bufio.NewScanner(bytes.NewReader(out))
	for sc.Scan() {
		f := strings.Split(sc.Text(), ";")
		if len(f) != 3 {
			t.Fatalf("bad line %q", sc.Text())
		}
		if f[0] == "=" {
			tt := caseTests[n]
			n++
			if got := hexString(javaUpper(tt.s)); got != f[1] {
				t.Errorf("javaUpper(%q) = %s, Java's %s", tt.s, got, f[1])
			}
			if got := hexString(javaLower(tt.s)); got != f[2] {
				t.Errorf("javaLower(%q) = %s, Java's %s", tt.s, got, f[2])
			}
			continue
		}
		cp, err := strconv.ParseUint(f[0], 16, 32)
		if err != nil {
			t.Fatalf("bad line %q", sc.Text())
		}
		r := rune(cp)
		seen[r] = true
		s := string(r)
		if got, want := hexString(javaUpper(s)), f[1]; got != want {
			t.Errorf("javaUpper(U+%04X) = %s, Java's %s", r, got, want)
		}
		if got, want := hexString(javaLower(s)), f[2]; got != want {
			t.Errorf("javaLower(U+%04X) = %s, Java's %s", r, got, want)
		}
	}
	if n != len(caseTests) {
		t.Fatalf("java mapped %d strings, want %d", n, len(caseTests))
	}
	if len(seen) < 2000 {
		t.Fatalf("java listed %d code points", len(seen))
	}
	// The others Java leaves alone: so must kc, of those Java defines,
	// which the Unicode of Go's tables may map.
	for _, tt := range caseTests {
		for _, r := range tt.s {
			if !seen[r] && (javaUpper(string(r)) != string(r) || javaLower(string(r)) != string(r)) {
				t.Errorf("U+%04X: kc maps it, Java doesn't", r)
			}
		}
	}
	for r := rune(0); r <= 0x7ff; r++ {
		if !seen[r] && utf8.ValidRune(r) && (javaUpper(string(r)) != string(r) || javaLower(string(r)) != string(r)) {
			t.Errorf("U+%04X: kc maps it, Java doesn't", r)
		}
	}
}

// hexString returns s's code points in hex, as caseDump prints them.
func hexString(s string) string {
	var b strings.Builder
	for i, r := range []rune(s) {
		if i > 0 {
			b.WriteByte(' ')
		}
		fmt.Fprintf(&b, "%x", r)
	}
	return b.String()
}

func TestUnsignedConversions(t *testing.T) {
	uint32T := types.Type{K: types.Class, C: &types.ClassSym{Name: "kotlin/UInt"}}
	ulongT := types.Type{K: types.Class, C: &types.ClassSym{Name: "kotlin/ULong"}}
	floatT, doubleT := types.Type{K: types.Float}, types.Type{K: types.Double}
	tests := []struct {
		x      any
		xt, rt types.Type
		want   any
	}{
		{int64(-1), ulongT, doubleT, 1.8446744073709552e19},
		{int64(-1), ulongT, floatT, float32(1.8446744e19)},
		{int64(-1), uint32T, floatT, float32(4.2949673e9)},
		// ulongToFloat rounds twice, through a Double.
		// 2^63 + 2^39 + 1 is 2^63 + 2^39 as a Double, a tie that the Float
		// rounds to even: 2^63, not 2^63 + 2^40.
		{int64(-0x7fff_ff7f_ffff_ffff), ulongT, floatT, float32(1 << 63)},
		{1e10, doubleT, uint32T, int64(-1)},
		{-5.0, doubleT, ulongT, int64(0)},
		{1.5e19, doubleT, ulongT, int64(-3446744073709551616)},
		{math.NaN(), doubleT, uint32T, int64(0)},
		{float32(2.5), floatT, uint32T, int64(2)},
	}
	for _, tt := range tests {
		got, ok := convertConst(tt.x, tt.xt, tt.rt)
		if !ok || got != tt.want {
			t.Errorf("convertConst(%v, %v, %v) = %v, %v; want %v", tt.x, tt.xt, tt.rt, got, ok, tt.want)
		}
	}
}
