package driver

import (
	"cmp"
	"slices"
	"strings"

	"github.com/barteo/kotlin-compiler-go/internal/lower"
	"github.com/barteo/kotlin-compiler-go/internal/syntax"
	"github.com/barteo/kotlin-compiler-go/psi"
)

// syntaxErrors returns the errors to report for a file that failed to
// parse with errs, kc's own: every syntax error kotlinc reports, from
// the recovering parser in psi (s, parsed if nil), as kotlinc reports one
// for each error element, and those of lower.TreeErrors. kc's errors that psi has no counterpart for are
// kept: those about features kc doesn't support, and, on lines psi
// reports nothing on, the errors parsing went on after (which kotlinc
// reports in later phases) and the error kc's parser stopped at if it is
// before psi's first.
//
// lerrs are the errors of lowering s to recover the file, each at a
// declaration or statement left out of it, which are kept on lines with
// no other error. kc's own errors on lines psi reports nothing on, where
// its parser is stricter than kotlinc's, are returned apart, in soft:
// kotlinc reports most such code in later phases, so a checker's error on
// the same line replaces one (see checkRecovered).
func syntaxErrors(path, src string, s *psi.Snapshot, errs, lerrs []*syntax.Error) (out, soft []*syntax.Error) {
	if s == nil {
		s = psi.Parse(path, src)
	}
	for _, d := range s.Diagnostics() {
		off := d.Range.Start
		if off == len(src) {
			// kotlinc reports an error at the end of the file before the
			// whitespace that ends it.
			off = len(strings.TrimRight(src, " \t\r\n"))
		}
		line, col, err := s.Position(off)
		if err != nil {
			continue
		}
		out = append(out, &syntax.Error{File: path, Pos: syntax.Pos{Line: line, Col: col}, Msg: d.Message, Name: "SYNTAX"})
	}
	// What kotlinc's grammar accepts and its raw FIR builder doesn't:
	// kc's parser stops at the first.
	out = append(out, lower.TreeErrors(s)...)
	lines := map[int]bool{}
	var first *syntax.Error // psi's first error
	for _, e := range out {
		lines[e.Pos.Line] = true
		if first == nil || before(e.Pos, first.Pos) {
			first = e
		}
	}
	softLines := map[int]bool{}
	for i, e := range errs {
		// errs[0] is the error kc's parser stopped at. After psi's first
		// error it is most likely a consequence of that one; before it,
		// kc's parser is stricter than kotlinc's, which reports most such
		// code in later phases.
		stop := i == 0 && first != nil && (!before(e.Pos, first.Pos) || onlySpaceBetween(src, e.Pos, first.Pos))
		switch {
		case e.Feature != "":
			out = append(out, e)
		case !stop && !lines[e.Pos.Line]:
			soft = append(soft, e)
			softLines[e.Pos.Line] = true
		}
	}
	for _, e := range lerrs {
		if !lines[e.Pos.Line] && !softLines[e.Pos.Line] {
			out = append(out, e)
			lines[e.Pos.Line] = true
		}
	}
	return sortErrors(out), sortErrors(soft)
}

// sortErrors sorts errs by position, and drops repeats of a message on a
// line.
func sortErrors(errs []*syntax.Error) []*syntax.Error {
	slices.SortStableFunc(errs, func(a, b *syntax.Error) int {
		return cmp.Or(cmp.Compare(a.Pos.Line, b.Pos.Line), cmp.Compare(a.Pos.Col, b.Pos.Col))
	})
	return slices.CompactFunc(errs, func(a, b *syntax.Error) bool {
		return a.Pos.Line == b.Pos.Line && a.Msg == b.Msg
	})
}

// onlySpaceBetween reports whether only whitespace is between a and b, a
// before b, in src: kc's parser stops at the end of the line where an
// annotation's name is missing, @ and a newline, which kotlinc's finds
// at the next token, after it.
func onlySpaceBetween(src string, a, b syntax.Pos) bool {
	lines := strings.Split(src, "\n")
	if a.Line < 1 || b.Line > len(lines) || a.Line > b.Line {
		return false
	}
	from := func(l string, col int) string {
		r := []rune(l)
		return string(r[min(max(col-1, 0), len(r)):])
	}
	to := func(l string, col int) string {
		r := []rune(l)
		return string(r[:min(max(col-1, 0), len(r))])
	}
	var between string
	if a.Line == b.Line {
		between = to(from(lines[a.Line-1], a.Col), b.Col-a.Col+1)
	} else {
		between = from(lines[a.Line-1], a.Col) + strings.Join(lines[a.Line:b.Line-1], "") + to(lines[b.Line-1], b.Col)
	}
	return strings.TrimSpace(between) == ""
}

// before reports whether a is before b.
func before(a, b syntax.Pos) bool {
	return a.Line < b.Line || a.Line == b.Line && a.Col < b.Col
}
