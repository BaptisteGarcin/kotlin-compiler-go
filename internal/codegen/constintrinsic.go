package codegen

import (
	"cmp"
	cf "github.com/barteo/kotlin-compiler-go/internal/classfile"
	"math"
	"strconv"
	"strings"
	"unicode"

	"github.com/barteo/kotlin-compiler-go/internal/syntax"
	"github.com/barteo/kotlin-compiler-go/internal/types"
)

// This file has what evaluator.of computes only in the contexts where
// Kotlin requires a constant (see evaluator): calls of the standard
// library's functions that kotlinc's FirExpressionEvaluator evaluates
// there (the checker's constIntrinsics, Kotlin 2.5's
// IntrinsicConstEvaluation), String.get, Enum.name and
// KCallable.name, and unsigned integers. The checker has found the
// expression constant: what's here computes it as the JVM, on which
// kotlinc evaluates it, does.
//
// An unsigned value is an int64 of its JVM bits, sign-extended from its
// width, as a UByte's 200u is the byte -56: as const fields and
// annotation arguments store it.

// unsignedWidth returns the width in bits of unsigned integer type t, or
// 0 if t isn't one.
func unsignedWidth(t types.Type) int {
	if t.K != types.Class || t.N || t.C == nil {
		return 0
	}
	switch t.C.Name {
	case "kotlin/UByte":
		return 8
	case "kotlin/UShort":
		return 16
	case "kotlin/UInt":
		return 32
	case "kotlin/ULong":
		return 64
	}
	return 0
}

// unsignedOf returns the value of an unsigned integer of width w from its
// bits v.
func unsignedOf(v int64, w int) uint64 {
	if w == 64 {
		return uint64(v)
	}
	return uint64(v) & (1<<w - 1)
}

// unsignedBits returns an unsigned integer of width w's value u as its
// bits, sign-extended.
func unsignedBits(u uint64, w int) int64 {
	switch w {
	case 8:
		return int64(int8(u))
	case 16:
		return int64(int16(u))
	case 32:
		return int64(int32(u))
	}
	return int64(u)
}

// wrapTo truncates integer v to the width of type t: an Int's, Short's,
// Byte's or Char's.
func wrapTo(v int64, t types.Type) int64 {
	switch t.K {
	case types.Int:
		return int64(int32(v))
	case types.Short:
		return int64(int16(v))
	case types.Byte:
		return int64(int8(v))
	case types.Char:
		return int64(uint16(v))
	}
	return v
}

func boolValue(b bool) int64 {
	if b {
		return 1
	}
	return 0
}

// constCall computes, in full mode, a call of a function kotlinc
// evaluates at compile time: x.f(), x.f(y) or Char(code).
func (ev evaluator) constCall(e *syntax.Call, depth int) (any, bool) {
	if len(e.Args) > 1 {
		return nil, false
	}
	var args []any
	var argTypes []types.Type
	for _, a := range e.Args {
		v, ok := ev.operand(a, depth)
		if !ok {
			return nil, false
		}
		args, argTypes = append(args, v), append(argTypes, a.Type())
	}
	switch f := e.Fun.(type) {
	case *syntax.Member:
		if f.Safe {
			return nil, false
		}
		x, ok := ev.of(f.X, depth+1)
		if !ok {
			return nil, false
		}
		return applyConst(callName(e, f.Name), x, f.X.Type(), args, argTypes, e.Type())
	case *syntax.Ident:
		if e.Builtin == types.ToChar && len(args) == 1 && argTypes[0].K == types.Int {
			// Char(code), which the checker has found in range.
			c, ok := args[0].(int64)
			return int64(uint16(c)), ok
		}
	}
	return nil, false
}

// operand computes x, an operand of a constant call: null is "null", to a
// String's plus.
func (ev evaluator) operand(x syntax.Expr, depth int) (any, bool) {
	if _, ok := x.(*syntax.NullLit); ok {
		return nil, true
	}
	return ev.of(x, depth+1)
}

// callName returns the name of the function call e calls, name in the
// source: its own, if the source names it by an import's alias.
func callName(e *syntax.Call, name string) string {
	if e.Sym != nil {
		return e.Sym.Name
	}
	switch e.Builtin {
	case types.StrUppercase:
		return "uppercase"
	case types.StrLowercase:
		return "lowercase"
	case types.StrGet:
		return "get"
	case types.StrPlus:
		return "plus"
	case types.ToString:
		return "toString"
	case types.ToInt:
		return "toInt"
	case types.ToLong:
		return "toLong"
	case types.ToShort:
		return "toShort"
	case types.ToByte:
		return "toByte"
	case types.ToChar:
		return "toChar"
	case types.ToFloat:
		return "toFloat"
	case types.ToDouble:
		return "toDouble"
	}
	return name
}

// binaryNames are the operator functions of binary operators.
var binaryNames = map[syntax.Kind]string{
	syntax.PLUS:    "plus",
	syntax.MINUS:   "minus",
	syntax.STAR:    "times",
	syntax.SLASH:   "div",
	syntax.PERCENT: "rem",
}

// constOperator computes, in full mode, binary operator e of constants
// that calls an operator function: an unsigned integer's arithmetic,
// or a comparison of Strings or unsigned integers.
func (ev evaluator) constOperator(e *syntax.Binary, depth int) (any, bool) {
	x, ok := ev.of(e.X, depth+1)
	if !ok {
		return nil, false
	}
	y, ok := ev.operand(e.Y, depth)
	if !ok {
		return nil, false
	}
	xt, yt := e.X.Type(), e.Y.Type()
	if name, ok := binaryNames[e.Op]; ok {
		return applyConst(name, x, xt, []any{y}, []types.Type{yt}, e.Type())
	}
	switch e.Op {
	case syntax.EQ, syntax.NE:
		v, ok := equalConst(x, xt, y, yt)
		if e.Op == syntax.NE {
			v = !v
		}
		return boolValue(v), ok
	case syntax.LT, syntax.GT, syntax.LE, syntax.GE:
		c, ok := compareConst(x, xt, y, yt)
		if !ok {
			return nil, false
		}
		switch e.Op {
		case syntax.LT:
			return boolValue(c < 0), true
		case syntax.GT:
			return boolValue(c > 0), true
		case syntax.LE:
			return boolValue(c <= 0), true
		}
		return boolValue(c >= 0), true
	}
	return nil, false
}

// applyConst computes x.name(args...) of constants: x of type xt, the
// arguments of types argTypes, the result of type rt.
func applyConst(name string, x any, xt types.Type, args []any, argTypes []types.Type, rt types.Type) (any, bool) {
	if xt.N || rt.N && name != "toString" {
		return nil, false
	}
	if len(args) == 0 {
		return unaryConst(name, x, xt, rt)
	}
	y, yt := args[0], argTypes[0]
	switch name {
	case "plus", "minus", "times", "div", "rem", "floorDiv", "mod":
		if xt.K == types.String {
			if name != "plus" {
				return nil, false
			}
			if y == nil {
				return x.(string) + "null", true
			}
			s, ok := stringOf(y, yt)
			return x.(string) + s, ok
		}
		return arithConst(name, x, xt, y, yt, rt)
	case "compareTo":
		c, ok := compareConst(x, xt, y, yt)
		return int64(c), ok
	case "equals":
		v, ok := equalConst(x, xt, y, yt)
		return boolValue(v), ok
	case "and", "or", "xor":
		a, ok1 := x.(int64)
		b, ok2 := y.(int64)
		if !ok1 || !ok2 {
			return nil, false
		}
		switch name {
		case "and":
			return a & b, true
		case "or":
			return a | b, true
		}
		return a ^ b, true // the bits of either sign-extended alike, as their result's
	case "shl", "shr", "ushr":
		a, ok1 := x.(int64)
		n, ok2 := y.(int64)
		if !ok1 || !ok2 {
			return nil, false
		}
		if w := unsignedWidth(xt); w != 0 {
			// UInt's and ULong's, whose shr shifts in zeros.
			u, s := unsignedOf(a, w), uint(n)&uint(w-1)
			if name == "shl" {
				return unsignedBits(u<<s, w), true
			}
			return unsignedBits(u>>s, w), true
		}
		mask := int64(63)
		if xt.K == types.Int {
			mask = 31
		}
		switch name {
		case "shl":
			return wrapTo(a<<(n&mask), xt), true
		case "shr":
			return a >> (n & mask), true
		}
		if xt.K == types.Int {
			return int64(int32(uint32(a) >> (n & mask))), true
		}
		return int64(uint64(a) >> (n & mask)), true
	case "get":
		s, ok1 := x.(string)
		i, ok2 := y.(int64)
		if !ok1 || !ok2 || xt.K != types.String {
			return nil, false
		}
		u := cf.Units(s)
		if i < 0 || i >= int64(len(u)) {
			return nil, false
		}
		return int64(u[i]), true
	case "trimMargin":
		s, ok1 := x.(string)
		prefix, ok2 := y.(string)
		if !ok1 || !ok2 || blank(prefix) {
			return nil, false
		}
		return trimMargin(s, prefix), true
	}
	return nil, false
}

// unaryConst computes x.name() of constant x of type xt, of type rt.
func unaryConst(name string, x any, xt types.Type, rt types.Type) (any, bool) {
	switch name {
	case "toString":
		return stringOf(x, xt)
	case "inc", "dec":
		d := int64(1)
		if name == "dec" {
			d = -1
		}
		switch x := x.(type) {
		case float64:
			return x + float64(d), true
		case float32:
			return x + float32(d), true
		case int64:
			if w := unsignedWidth(xt); w != 0 {
				return unsignedBits(unsignedOf(x, w)+uint64(d), w), true
			}
			return wrapTo(x+d, xt), true
		}
	case "unaryMinus":
		switch x := x.(type) {
		case float64:
			return -x, true
		case float32:
			return -x, true
		case int64:
			return wrapTo(-x, rt), true
		}
	case "unaryPlus":
		return x, true
	case "not":
		if b, ok := x.(int64); ok && xt.K == types.Bool {
			return b ^ 1, true
		}
	case "inv":
		if a, ok := x.(int64); ok {
			if w := unsignedWidth(xt); w != 0 {
				return unsignedBits(^unsignedOf(a, w), w), true
			}
			return wrapTo(^a, xt), true
		}
	case "toInt", "toLong", "toShort", "toByte", "toChar", "toFloat", "toDouble",
		"toUByte", "toUShort", "toUInt", "toULong":
		return convertConst(x, xt, rt)
	case "uppercase", "lowercase", "trim", "trimStart", "trimEnd", "trimIndent", "trimMargin":
		s, ok := x.(string)
		if !ok || xt.K != types.String {
			return nil, false
		}
		switch name {
		case "uppercase":
			return javaUpper(s), true
		case "lowercase":
			return javaLower(s), true
		case "trim":
			return strings.TrimFunc(s, kotlinSpace), true
		case "trimStart":
			return strings.TrimLeftFunc(s, kotlinSpace), true
		case "trimEnd":
			return strings.TrimRightFunc(s, kotlinSpace), true
		case "trimIndent":
			return trimIndent(s), true
		}
		return trimMargin(s, "|"), true
	}
	return nil, false
}

// stringOf returns constant x of type t as its toString() does.
func stringOf(x any, t types.Type) (string, bool) {
	if w := unsignedWidth(t); w != 0 {
		v, ok := x.(int64)
		return strconv.FormatUint(unsignedOf(v, w), 10), ok
	}
	return constString(x, t.NonNull())
}

// numberOf returns integer constant x of type t as an int64, if it is a
// signed integer's or Char's, or as a uint64, if it is an unsigned
// integer's, or a float64, if it is a Float's or Double's.
func numberOf(x any, t types.Type) (i int64, u uint64, f float64, kind byte) {
	switch x := x.(type) {
	case float64:
		return 0, 0, x, 'f'
	case float32:
		return 0, 0, float64(x), 'f'
	case int64:
		if w := unsignedWidth(t); w != 0 {
			return 0, unsignedOf(x, w), 0, 'u'
		}
		return x, 0, 0, 'i'
	}
	return 0, 0, 0, 0
}

// arithConst computes x.name(y) of numbers, or a Char's plus and minus,
// as the JVM does, the result of type rt.
func arithConst(name string, x any, xt types.Type, y any, yt types.Type, rt types.Type) (any, bool) {
	a, ua, fa, ka := numberOf(x, xt)
	b, ub, fb, kb := numberOf(y, yt)
	switch {
	case ka == 0 || kb == 0:
		return nil, false
	case rt.K == types.Float || rt.K == types.Double:
		if ka == 'i' {
			fa = float64(a)
		}
		if kb == 'i' {
			fb = float64(b)
		}
		if ka == 'u' || kb == 'u' {
			return nil, false
		}
		float := rt.K == types.Float
		if float {
			fa, fb = float64(float32(fa)), float64(float32(fb))
		}
		var v float64
		switch name {
		case "plus":
			v = fa + fb
		case "minus":
			v = fa - fb
		case "times":
			v = fa * fb
		case "div":
			v = fa / fb
		case "rem":
			v = math.Mod(fa, fb)
		case "mod":
			// Double's and Float's mod: the remainder with the divisor's
			// sign.
			v = math.Mod(fa, fb)
			if v != 0 && math.Signbit(v) != math.Signbit(fb) {
				v += fb
			}
		default:
			return nil, false
		}
		if float {
			return float32(v), true
		}
		return v, true
	case ka == 'u' && kb == 'u':
		w := unsignedWidth(rt)
		if w == 0 {
			return nil, false
		}
		var v uint64
		switch name {
		case "plus":
			v = ua + ub
		case "minus":
			v = ua - ub
		case "times":
			v = ua * ub
		case "div", "floorDiv":
			if ub == 0 {
				return nil, false
			}
			v = ua / ub
		case "rem", "mod":
			if ub == 0 {
				return nil, false
			}
			v = ua % ub
		}
		return unsignedBits(v, w), true
	case ka == 'i' && kb == 'i':
		if !rt.IsIntLike() && rt.K != types.Long {
			return nil, false
		}
		var v int64
		switch name {
		case "plus":
			v = a + b
		case "minus":
			v = a - b
		case "times":
			v = a * b
		case "div":
			if b == 0 {
				return nil, false
			}
			v = a / b // Go truncates, and wraps MIN_VALUE / -1, as the JVM does
		case "rem":
			if b == 0 {
				return nil, false
			}
			v = a % b
		case "floorDiv":
			if b == 0 {
				return nil, false
			}
			v = a / b
			if (a^b) < 0 && v*b != a {
				v--
			}
		case "mod":
			if b == 0 {
				return nil, false
			}
			v = a % b
			if v != 0 && (v^b) < 0 {
				v += b
			}
		}
		return wrapTo(v, rt), true
	}
	return nil, false
}

// compareConst compares constants x and y as their compareTo does: a
// String's as Java's String.compareTo, by UTF-16 units, numbers', Chars'
// and Booleans' as -1, 0 or 1, Floats and Doubles by their total order.
func compareConst(x any, xt types.Type, y any, yt types.Type) (int, bool) {
	if xt.K == types.String {
		s, ok1 := x.(string)
		t, ok2 := y.(string)
		if !ok1 || !ok2 || yt.K != types.String {
			return 0, false
		}
		return javaStringCompare(s, t), true
	}
	if xt.K == types.Bool || yt.K == types.Bool {
		a, ok1 := x.(int64)
		b, ok2 := y.(int64)
		return cmp.Compare(a, b), ok1 && ok2 && xt.K == yt.K
	}
	a, ua, fa, ka := numberOf(x, xt)
	b, ub, fb, kb := numberOf(y, yt)
	switch {
	case ka == 0 || kb == 0:
		return 0, false
	case ka == 'u' && kb == 'u':
		return cmp.Compare(ua, ub), true
	case ka == 'u' || kb == 'u':
		return 0, false
	case ka == 'f' || kb == 'f':
		if ka == 'i' {
			fa = float64(a)
		}
		if kb == 'i' {
			fb = float64(b)
		}
		return javaCompare(fa, fb), true
	}
	return cmp.Compare(a, b), true
}

// javaStringCompare compares s and t as Java's String.compareTo does: the
// difference of their first different UTF-16 units, or of their lengths.
func javaStringCompare(s, t string) int {
	a, b := cf.Units(s), cf.Units(t)
	for i := range min(len(a), len(b)) {
		if a[i] != b[i] {
			return int(a[i]) - int(b[i])
		}
	}
	return len(a) - len(b)
}

// equalConst reports whether constants x and y are equal, as their
// equals: of the same type, and Floats and Doubles by their bits, all NaNs
// alike.
func equalConst(x any, xt types.Type, y any, yt types.Type) (bool, bool) {
	if y == nil || x == nil {
		return x == y, true
	}
	xt, yt = xt.NonNull(), yt.NonNull()
	if xt.K != yt.K || xt.K == types.Class && (xt.C == nil || yt.C == nil || xt.C.Name != yt.C.Name) {
		_, xs := x.(string)
		_, ys := y.(string)
		if xs || ys {
			return false, xs == ys || yt.K == types.Any || xt.K == types.Any
		}
		return false, yt.K == types.Any || xt.K == types.Any || isNumberKind(xt.K) && isNumberKind(yt.K)
	}
	switch x := x.(type) {
	case float64:
		v, ok := y.(float64)
		return javaCompare(x, v) == 0, ok
	case float32:
		v, ok := y.(float32)
		return javaCompare(float64(x), float64(v)) == 0, ok
	}
	return x == y, true
}

func isNumberKind(k types.Kind) bool {
	switch k {
	case types.Int, types.Long, types.Short, types.Byte, types.Float, types.Double, types.Char, types.Bool:
		return true
	}
	return false
}

// convertConst converts number or Char x of type xt to type rt, as its
// toInt(), toUInt() and the like do.
func convertConst(x any, xt, rt types.Type) (any, bool) {
	a, ua, fa, ka := numberOf(x, xt)
	if ka == 0 {
		return nil, false
	}
	if w := unsignedWidth(rt); w != 0 {
		switch ka {
		case 'i':
			return unsignedBits(uint64(a), w), true
		case 'u':
			return unsignedBits(ua, w), true
		}
		// Double's and Float's toUInt() and toULong().
		switch w {
		case 32:
			return unsignedBits(uint64(doubleToUInt(fa)), w), true
		case 64:
			return unsignedBits(doubleToULong(fa), w), true
		}
		return nil, false
	}
	switch rt.K {
	case types.Float, types.Double:
		var v float64
		switch ka {
		case 'i':
			if rt.K == types.Float {
				return float32(a), true // rounded once, as the JVM's i2f and l2f
			}
			v = float64(a)
		case 'u':
			v = float64(ua) // as ulongToDouble rounds it, once
		default:
			v = fa
		}
		if rt.K == types.Float {
			return float32(v), true // a ULong's rounded twice, as ulongToFloat does
		}
		return v, true
	case types.Int, types.Long, types.Short, types.Byte, types.Char:
		switch ka {
		case 'i':
			return wrapTo(a, rt), true
		case 'u':
			return wrapTo(int64(ua), rt), true
		}
		// Float's and Double's: toShort(), toByte() and toChar() go
		// through toInt().
		return wrapTo(floatToInt(fa, rt.K != types.Long), rt), true
	}
	return nil, false
}

// doubleToUInt converts a Double to a UInt as the standard library does:
// NaN to 0, out-of-range values to the nearest bound, others toward zero.
func doubleToUInt(v float64) uint32 {
	switch {
	case math.IsNaN(v), v <= 0:
		return 0
	case v >= math.MaxUint32:
		return math.MaxUint32
	}
	return uint32(v)
}

// doubleToULong converts a Double to a ULong as the standard library
// does.
func doubleToULong(v float64) uint64 {
	switch {
	case math.IsNaN(v), v <= 0:
		return 0
	case v >= math.MaxUint64:
		return math.MaxUint64
	case v < math.MaxInt64:
		return uint64(int64(v))
	}
	return uint64(int64(v-9223372036854775808.0)) + 1<<63
}

// constIndex computes, in full mode, s[i] of a constant String: a Char.
func (ev evaluator) constIndex(e *syntax.Index, depth int) (any, bool) {
	if len(e.Args) != 1 || e.X.Type().K != types.String || e.X.Type().N {
		return nil, false
	}
	x, ok := ev.of(e.X, depth+1)
	if !ok {
		return nil, false
	}
	i, ok := ev.of(e.Args[0], depth+1)
	if !ok {
		return nil, false
	}
	return applyConst("get", x, e.X.Type(), []any{i}, []types.Type{e.Args[0].Type()}, e.Type())
}

// enumEntryName returns the name of the enum entry x reads, E.A or A
// imported, maybe under another name, or "" if x isn't one.
func enumEntryName(x syntax.Expr) string {
	var v *types.VarSym
	switch x := x.(type) {
	case *syntax.Ident:
		if x.Sym == nil && x.Member != nil {
			return enumEntryName(x.Member)
		}
		v = x.Sym
	case *syntax.Member:
		v = cmp.Or(x.Field, x.Prop)
	}
	if v == nil || v.Kind != types.Static || v.Owner == nil {
		return ""
	}
	v.Owner.Ensure()
	for _, e := range v.Owner.Entries {
		if e == v.Name {
			return e
		}
	}
	return ""
}

// enumName returns the value of E.A.name, which kotlinc computes without
// reading the entry, and so without initializing its class, or "" if x
// isn't one.
func enumName(x *syntax.Member) string {
	if x.Safe || x.Getter == nil || x.Getter.Name != "name" || len(x.Getter.Params) != 0 {
		return ""
	}
	return enumEntryName(x.X)
}

// javaUpper returns s as Java's s.toUpperCase(Locale.ROOT) does, as
// Kotlin's uppercase(): with Unicode's full case mappings, ß to SS, and
// Java 21's Unicode (see specialUpper).
func javaUpper(s string) string {
	var b strings.Builder
	for _, r := range s {
		if u, ok := specialUpper[r]; ok {
			b.WriteString(u)
			continue
		}
		b.WriteRune(unicode.ToUpper(r))
	}
	return b.String()
}

// javaLower returns s as Java's s.toLowerCase(Locale.ROOT) does, as
// Kotlin's lowercase(): İ to i and a combining dot, and a capital sigma
// that ends a word to a final sigma, as Java's ConditionalSpecialCasing.
func javaLower(s string) string {
	rs := []rune(s)
	var b strings.Builder
	for i, r := range rs {
		if l, ok := specialLower[r]; ok {
			b.WriteString(l)
			continue
		}
		if r == 'Σ' && finalSigma(rs, i) {
			b.WriteRune('ς')
			continue
		}
		b.WriteRune(unicode.ToLower(r))
	}
	return b.String()
}

// finalSigma reports whether the capital sigma rs[i] is final, as Java's
// ConditionalSpecialCasing.isFinalCased finds it: a cased letter before it
// in its word, and none after it. Words are as Java's word BreakIterator
// finds them (wordBoundary), for the text in which this matters.
func finalSigma(rs []rune, i int) bool {
	for j := i; !wordBoundary(rs, j); j-- {
		if javaCased(rs[j-1]) {
			for k := i + 1; !wordBoundary(rs, k); k++ {
				if javaCased(rs[k]) {
					return false
				}
			}
			return true
		}
	}
	return false
}

// wordBoundary reports whether a word starts or ends before rs[i], as
// Unicode's word boundary rules have it for letters, digits and the
// punctuation within words: between two letters or digits, or before or
// after a mark or connector, there's none, and none around a full stop,
// an apostrophe, a colon or a middle dot between two letters, as in
// "ΑΣ.Β".
func wordBoundary(rs []rune, i int) bool {
	if i <= 0 || i >= len(rs) {
		return true
	}
	word := func(r rune) bool {
		return unicode.IsLetter(r) || unicode.IsDigit(r) || unicode.IsMark(r) || unicode.Is(unicode.Pc, r)
	}
	mid := func(j int) bool {
		switch rs[j] {
		case '.', '\'', ':', '·', '\u2018', '\u2019', '\u2024', '\u2027', '\ufe13', '\ufe52', '\ufe55', '\uff07', '\uff0e', '\uff1a', '\u05f4':
			return j > 0 && j+1 < len(rs) && unicode.IsLetter(rs[j-1]) && unicode.IsLetter(rs[j+1])
		}
		return false
	}
	a, b := rs[i-1], rs[i]
	switch {
	case word(a) && word(b):
		return false
	case mid(i) && word(a), mid(i-1) && word(b):
		return false
	}
	return true
}

// javaCased reports whether r is cased, as Java's
// ConditionalSpecialCasing.isCased finds it, in Java 21's Unicode.
func javaCased(r rune) bool {
	if c, ok := casedJava[r]; ok {
		return c
	}
	switch {
	case unicode.Is(unicode.Lu, r), unicode.Is(unicode.Ll, r), unicode.Is(unicode.Lt, r):
		return true
	case 0x02B0 <= r && r <= 0x02B8, 0x02C0 <= r && r <= 0x02C1, 0x02E0 <= r && r <= 0x02E4,
		r == 0x0345, r == 0x037A, 0x1D2C <= r && r <= 0x1D61, 0x2160 <= r && r <= 0x217F,
		0x24B6 <= r && r <= 0x24E9:
		return true
	}
	return false
}

// canonicalNaN returns constant v, but a NaN as Float.NaN's or
// Double.NaN's bits, as kotlinc writes those of constant expressions
// (Kotlin 2.5's NormalizeNaNValuesInConstContext).
func canonicalNaN(v any) any {
	switch f := v.(type) {
	case float64:
		if f != f {
			return math.Float64frombits(0x7ff8000000000000)
		}
	case float32:
		if f != f {
			return math.Float32frombits(0x7fc00000)
		}
	}
	return v
}
