package codegen

import (
	"cmp"
	"math"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	cf "github.com/barteo/kotlin-compiler-go/internal/classfile"
	"github.com/barteo/kotlin-compiler-go/internal/syntax"
	"github.com/barteo/kotlin-compiler-go/internal/types"
)

// constValue returns the value of const property p, as kotlinc inlines
// it into the code that reads it and writes it as its field's
// ConstantValue, or false if kc can't compute it: then its static
// initializer assigns it, and code reads its field.
func constValue(p *types.VarSym) (any, bool) {
	pd, ok := p.Decl.(*syntax.PropDecl)
	if !ok || !p.Const || p.Type.N {
		return nil, false
	}
	v, ok := evaluator{full: true}.of(pd.Init, 0)
	if !ok {
		return nil, false
	}
	switch t := p.Type; {
	case unsignedWidth(t) != 0:
		_, ok = v.(int64) // its bits
	case t.K == types.String:
		_, ok = v.(string)
	case t.K == types.Double:
		_, ok = v.(float64)
	case t.K == types.Float:
		_, ok = v.(float32)
	case t.K == types.Long || t.IsIntLike():
		_, ok = v.(int64)
	default:
		ok = false
	}
	return v, ok
}

// constPool returns the constant pool entry of the value of const
// property p, or 0 if kc can't compute it. A NaN is the canonical one,
// as with Kotlin 2.5's NormalizeNaNValuesInConstContext.
func constPool(c *cf.Class, p *types.VarSym) uint16 {
	v, ok := constValue(p)
	if !ok {
		return 0
	}
	v = canonicalNaN(v)
	switch v := v.(type) {
	case string:
		if cf.ModifiedUTF8Len(v) > cf.MaxStringConstant {
			return 0 // too long for a ConstantValue: the initializer assigns it
		}
		return c.String(v)
	case float64:
		return c.Double(v)
	case float32:
		return c.Float(v)
	case int64:
		if desc(p.Type) == "J" { // a Long or a ULong
			return c.Long(v)
		}
		return c.Int(int32(v))
	}
	return 0
}

// constProp pushes the value of const property p: the value itself, as
// kotlinc inlines it, or else its static field.
func (g *gen) constProp(p *types.VarSym) {
	v, ok := constValue(p)
	if ok {
		v = canonicalNaN(v) // NormalizeNaNValuesInConstContext
	}
	if !ok && p.Constant != nil {
		v, ok = p.Constant, true // a compiled Kotlin one
	}
	if !ok {
		owner := p.Facade
		if p.Kind != types.Global {
			owner = p.ConstOwner().Name
		}
		g.code.FieldInsn(cf.GETSTATIC, owner, p.Name, desc(p.Type))
		return
	}
	g.pushConst(v, p.Type)
}

// pushConst pushes constant v of type t, as constValue and
// types.VarSym.Constant hold it.
func (g *gen) pushConst(v any, t types.Type) {
	switch v := v.(type) {
	case string:
		g.code.Sconst(v)
	case float64:
		g.code.Dconst(v)
	case float32:
		g.code.Fconst(v)
	case int64:
		if desc(t) == "J" { // a Long or a ULong
			g.code.Lconst(v)
		} else {
			g.code.Iconst(int32(v))
		}
	}
}

// constDecls returns the consts whose fields class cd holds: an
// object's, or its companion object's.
func constDecls(cd *syntax.ClassDecl) []*syntax.PropDecl {
	var out []*syntax.PropDecl
	add := func(d *syntax.ClassDecl) {
		for _, m := range d.Members {
			if pd, ok := m.(*syntax.PropDecl); ok && pd.Sym != nil && pd.Sym.Const {
				out = append(out, pd)
			}
		}
	}
	if cd.Object && (cd.Sym.CompanionOf == nil || interfaceCompanion(cd.Sym)) {
		add(cd) // an interface's companion has them too, as kotlinc's
	}
	for _, m := range cd.Members {
		if ccd, ok := m.(*syntax.ClassDecl); ok && ccd.Sym != nil && ccd.Sym == cd.Sym.Companion {
			n := len(out)
			add(ccd)
			if cd.Sym.Interface {
				// An interface's fields are public: its companion keeps
				// its private consts.
				out = append(out[:n], slices.DeleteFunc(out[n:], func(pd *syntax.PropDecl) bool { return pd.Visibility == syntax.Private })...)
			}
		}
	}
	return out
}

// defaultInit reports whether init, property p's initializer, is the
// default value of p's field, which kotlinc doesn't store: a constant zero,
// false or '\u0000' for a primitive field, but not -0.0, or null.
func defaultInit(p *types.VarSym, init syntax.Expr) bool {
	if d := desc(types.FieldType(p)); len(d) != 1 {
		_, null := init.(*syntax.NullLit)
		return null
	}
	if lit, ok := init.(*syntax.IntLit); ok && lit.Unsigned {
		return lit.Val == 0 // a UInt's or ULong's
	}
	switch v, _ := constOf(init, 0); v := v.(type) {
	case int64:
		return v == 0
	case float64:
		return math.Float64bits(v) == 0
	case float32:
		return math.Float32bits(v) == 0
	}
	return false
}

// constOf computes the value of a constant expression, as evaluator.of
// does, outside the contexts where Kotlin requires a constant.
func constOf(e syntax.Expr, depth int) (any, bool) { return evaluator{}.of(e, depth) }

// RequiredConstValue computes the value of e, a checked constant
// expression in a context where Kotlin requires a constant, such as an
// annotation's argument, as ConstValue does, also with the standard
// library's functions kotlinc evaluates there and unsigned arithmetic.
// The checker compares the arguments of expect and actual annotations
// with it.
func RequiredConstValue(e syntax.Expr) (any, bool) { return evaluator{full: true}.of(e, 0) }

// constTrim computes a call of trimIndent() or trimMargin() on a
// constant String, as evaluator.constTrim does.
func constTrim(e *syntax.Call, depth int) (string, bool) { return evaluator{}.constTrim(e, depth) }

// stringOf returns constant v of type t as a string template shows it:
// an unsigned integer's only in full mode.
func (ev evaluator) stringOf(v any, t types.Type) (string, bool) {
	if ev.full {
		return stringOf(v, t)
	}
	return constString(v, t)
}

// evaluator computes constant expressions. full is set in the contexts
// where Kotlin requires a constant, a const val's initializer and an
// annotation's arguments, which the checker has found constant: there it
// also computes the standard library's functions that kotlinc evaluates
// at compile time (see evaluator.intrinsic), and unsigned arithmetic.
type evaluator struct{ full bool }

// of computes the value of a constant expression: literals, string
// concatenation, arithmetic on Int and Long, and other const properties.
// Int, Long, Char, Byte, Short and Boolean values are int64s, Doubles
// float64s, Floats float32s and Strings strings. depth guards against a
// const that refers to itself.
func (ev evaluator) of(e syntax.Expr, depth int) (any, bool) {
	if depth > 32 || e == nil {
		return nil, false
	}
	switch e := e.(type) {
	case *syntax.IntLit:
		if e.Unsigned {
			if w := unsignedWidth(e.Type()); w != 0 && ev.full {
				return unsignedBits(uint64(e.Val), w), true
			}
			return nil, false
		}
		if e.Type().K == types.Int {
			return int64(int32(e.Val)), true
		}
		return e.Val, true
	case *syntax.DoubleLit:
		return e.Val, true
	case *syntax.FloatLit:
		return e.Val, true
	case *syntax.CharLit:
		return int64(e.Val), true
	case *syntax.BoolLit:
		if e.Val {
			return int64(1), true
		}
		return int64(0), true
	case *syntax.StringLit:
		s := ""
		for _, part := range e.Parts {
			if part.X == nil {
				s += part.Lit
				continue
			}
			if _, ok := part.X.(*syntax.NullLit); ok {
				s += "null" // "1 ${null}"
				continue
			}
			v, ok := ev.of(part.X, depth+1)
			if !ok {
				return nil, false
			}
			str, ok := ev.stringOf(v, part.X.Type())
			if !ok {
				return nil, false
			}
			s += str
		}
		return s, true
	case *syntax.Ident:
		if e.Sym == nil && e.Member != nil {
			return ev.of(e.Member, depth+1) // an imported member, or this.X
		}
		return ev.constRef(e.Sym, depth)
	case *syntax.Member:
		if e.Prop == nil && e.Name == "length" && !e.Safe && e.X.Type().K == types.String && !e.X.Type().N {
			// A constant String's length, in UTF-16 units: "abc".length.
			if v, ok := ev.of(e.X, depth+1); ok {
				if s, ok := v.(string); ok {
					return int64(len(cf.Units(s))), true
				}
			}
			return nil, false
		}
		if e.Builtin == types.CharCode && !e.Safe {
			return ev.of(e.X, depth+1) // a constant Char's code
		}
		if ev.full {
			if name := enumName(e); name != "" {
				return name, true // E.A.name
			}
			if e.Builtin == types.RefName {
				if l, ok := e.X.(*syntax.Lambda); ok && l.Ref != nil {
					if l.Ref.Shown {
						return nil, false
					}
					return l.RefName(), true // O::f.name, which doesn't read O
				}
				return ev.of(e.X, depth+1) // ::f.name, the literal
			}
		}
		if e.Static != nil && e.Field != nil {
			if v, ok := builtinConsts[e.Static.Name+"."+e.Name]; ok {
				return v, true // Char.MAX_VALUE
			}
			return ev.constRef(e.Field, depth) // Activity.RESULT_OK
		}
		return ev.constRef(e.Prop, depth)
	case *syntax.Unary:
		if v, ok := literalUnaryLong(e); ok {
			return v, true
		}
		v, ok := ev.of(e.X, depth+1)
		if !ok || e.Call != nil {
			return nil, false
		}
		switch e.Op {
		case syntax.MINUS:
			switch v := v.(type) {
			case int64:
				return wrap(-v, e.Type()), true
			case float64:
				return -v, true
			case float32:
				return -v, true
			}
		case syntax.PLUS:
			return v, true
		case syntax.NOT:
			if b, ok := v.(int64); ok && e.X.Type().K == types.Bool {
				return 1 - b, true
			}
		}
	case *syntax.Binary:
		if ev.full && (e.Call != nil || e.X.Type().K == types.String && e.Op != syntax.PLUS) {
			// An unsigned integer's operator, or Strings' comparison.
			return ev.constOperator(e, depth)
		}
		return ev.constBinary(e, depth)
	case *syntax.Index:
		if ev.full {
			return ev.constIndex(e, depth)
		}
	case *syntax.Checked:
		if ev.full && e.SAM == nil {
			return ev.of(e.X, depth+1)
		}
	case *syntax.Call:
		if v, ok := literalCallLong(e); ok {
			return v, true
		}
		if w := unsignedWidth(e.Type()); w != 0 && ev.full && e.Ctor != nil && len(e.Args) == 1 {
			// UInt(1): an unsigned type's constructor of a constant
			// of its signed type, as kotlinc evaluates it.
			if v, ok := ev.of(e.Args[0], depth+1); ok {
				if n, ok := v.(int64); ok {
					return unsignedBits(uint64(n), w), true
				}
			}
			return nil, false
		}
		var v any
		ok, done := false, true
		switch e.Builtin {
		case types.Bitwise:
			v, ok = ev.constBitwise(e, depth)
		case types.ToInt, types.ToLong, types.ToShort, types.ToByte, types.ToChar:
			v, ok = ev.constConvert(e, depth)
		case types.ToFloat, types.ToDouble:
			v, ok = ev.constFloat(e, depth)
		default:
			done = false
		}
		if ok || done && !ev.full {
			return v, ok // in full mode, Char(code) and an unsigned integer's are constCall's
		}
		if s, ok := ev.constTrim(e, depth); ok {
			return s, true
		}
		if ev.full {
			return ev.constCall(e, depth)
		}
	}
	return nil, false
}

// constTrim computes a call of the standard library's trimIndent() or
// trimMargin() on a constant String, which kotlinc evaluates at compile
// time: """...""".trimIndent() is a constant, as with a const val.
func (ev evaluator) constTrim(e *syntax.Call, depth int) (string, bool) {
	f := e.Sym
	m, ok := e.Fun.(*syntax.Member)
	if f == nil || !ok || m.Safe || f.Facade != "kotlin/text/StringsKt" || !f.Ext || f.Recv.K != types.String || f.Recv.N {
		return "", false
	}
	v, ok := ev.of(m.X, depth+1)
	s, isString := v.(string)
	if !ok || !isString {
		return "", false
	}
	switch {
	case f.Name == "trimIndent" && len(e.Args) == 0:
		return trimIndent(s), true
	case f.Name == "trimMargin" && len(e.Args) <= 1:
		prefix := "|"
		if len(e.Args) == 1 {
			v, ok := ev.of(e.Args[0], depth+1)
			if prefix, isString = v.(string); !ok || !isString {
				return "", false
			}
		}
		if blank(prefix) {
			return "", false // trimMargin throws
		}
		return trimMargin(s, prefix), true
	}
	return "", false
}

// trimIndent is Kotlin's String.trimIndent(): the lines without their
// common indent, and without the first and last if they are blank.
func trimIndent(s string) string {
	lines := kotlinLines(s)
	indent := -1 // in chars, of whitespace, which is all in the BMP
	for _, l := range lines {
		if !blank(l) {
			if w := utf8.RuneCountInString(l) - utf8.RuneCountInString(strings.TrimLeftFunc(l, kotlinSpace)); indent < 0 || w < indent {
				indent = w
			}
		}
	}
	return reindent(lines, func(l string) (string, bool) {
		for range indent {
			_, n := utf8.DecodeRuneInString(l)
			l = l[n:]
		}
		return l, true
	})
}

// trimMargin is Kotlin's String.trimMargin(prefix): the lines without
// the whitespace and prefix they start with, and without the first and
// last if they are blank.
func trimMargin(s, prefix string) string {
	return reindent(kotlinLines(s), func(l string) (string, bool) {
		rest := strings.TrimLeftFunc(l, kotlinSpace)
		if rest == "" || !strings.HasPrefix(rest, prefix) {
			return "", false
		}
		return rest[len(prefix):], true
	})
}

// reindent joins lines, cut by cut where it reports true, leaving out the
// first and the last if they are blank, as Kotlin's reindent.
func reindent(lines []string, cut func(string) (string, bool)) string {
	var out []string
	for i, l := range lines {
		if (i == 0 || i == len(lines)-1) && blank(l) {
			continue
		}
		if c, ok := cut(l); ok {
			l = c
		}
		out = append(out, l)
	}
	return strings.Join(out, "\n")
}

// kotlinLines splits s at \r\n, \n and \r, as Kotlin's lines().
func kotlinLines(s string) []string {
	var lines []string
	start := 0
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case '\n':
			lines = append(lines, s[start:i])
			start = i + 1
		case '\r':
			lines = append(lines, s[start:i])
			if i+1 < len(s) && s[i+1] == '\n' {
				i++
			}
			start = i + 1
		}
	}
	return append(lines, s[start:])
}

// blank reports whether s is all whitespace, as Kotlin's isBlank().
func blank(s string) bool { return strings.TrimLeftFunc(s, kotlinSpace) == "" }

// kotlinSpace reports whether r is whitespace to Kotlin on the JVM: to
// Character.isWhitespace or isSpaceChar.
func kotlinSpace(r rune) bool {
	return unicode.In(r, unicode.Zs, unicode.Zl, unicode.Zp) || '\t' <= r && r <= '\r' || 0x1c <= r && r <= 0x1f
}

// constConvert computes an integral constant's conversion to another
// integral type: 2654435769.toInt().
func (ev evaluator) constConvert(e *syntax.Call, depth int) (any, bool) {
	m, ok := e.Fun.(*syntax.Member)
	if !ok || m.Safe || len(e.Args) != 0 {
		return nil, false
	}
	switch m.X.Type().K {
	case types.Int, types.Long, types.Short, types.Byte, types.Char, types.Float, types.Double:
	default:
		return nil, false
	}
	x, ok := ev.of(m.X, depth+1)
	if !ok {
		return nil, false
	}
	var v int64
	switch x := x.(type) {
	case int64:
		v = x
	case float32:
		v = floatToInt(float64(x), e.Builtin != types.ToLong)
	case float64:
		v = floatToInt(x, e.Builtin != types.ToLong)
	default:
		return nil, false
	}
	switch e.Builtin {
	case types.ToInt:
		return int64(int32(v)), true
	case types.ToShort:
		return int64(int16(v)), true
	case types.ToByte:
		return int64(int8(v)), true
	case types.ToChar:
		return int64(uint16(v)), true
	}
	return v, true
}

// floatToInt converts a Float's or a Double's value to an Int's, if
// toInt, or else to a Long's, as the JVM's f2i and d2l do: toward zero,
// NaN to 0, and out-of-range values to the nearest bound.
func floatToInt(v float64, toInt bool) int64 {
	lo, hi := float64(math.MinInt64), float64(math.MaxInt64)
	if toInt {
		lo, hi = math.MinInt32, math.MaxInt32
	}
	switch {
	case math.IsNaN(v):
		return 0
	case v <= lo:
		return int64(lo)
	case v >= hi:
		if toInt {
			return math.MaxInt32
		}
		return math.MaxInt64
	}
	return int64(v)
}

// constFloat computes x.toFloat() or x.toDouble() of a constant number,
// as an annotation argument +1.0.toFloat().
func (ev evaluator) constFloat(e *syntax.Call, depth int) (any, bool) {
	m, ok := e.Fun.(*syntax.Member)
	if !ok || m.Safe || len(e.Args) != 0 {
		return nil, false
	}
	x, ok := ev.of(m.X, depth+1)
	if !ok {
		return nil, false
	}
	var v float64
	switch x := x.(type) {
	case float64:
		v = x
	case float32:
		v = float64(x)
	case int64:
		if e.Builtin == types.ToFloat {
			return float32(x), true // rounded once, as the JVM's i2f and l2f
		}
		return float64(x), true
	default:
		return nil, false
	}
	if e.Builtin == types.ToFloat {
		return float32(v), true
	}
	return v, true
}

// constBitwise computes Int's, Long's or Boolean's bitwise function of
// constants, Booleans being 0 or 1. A
// shift's count is masked to the receiver's width, as the JVM does.
func (ev evaluator) constBitwise(e *syntax.Call, depth int) (any, bool) {
	m := e.Fun.(*syntax.Member)
	if m.Safe {
		return nil, false
	}
	x, ok := ev.of(m.X, depth+1)
	if !ok {
		return nil, false
	}
	a := x.(int64)
	switch m.Name {
	case "inv":
		return wrap(^a, e.Type()), true
	case "not":
		return a ^ 1, true // Boolean's
	}
	y, ok := ev.of(e.Args[0], depth+1)
	if !ok {
		return nil, false
	}
	b := y.(int64)
	t := e.Type()
	mask := int64(63)
	if t.K == types.Int {
		mask = 31
	}
	switch m.Name {
	case "and":
		return a & b, true
	case "or":
		return a | b, true
	case "xor":
		return a ^ b, true
	case "shl":
		return wrap(a<<(b&mask), t), true
	case "shr":
		return a >> (b & mask), true // a Long, or an Int sign-extended to one
	case "ushr":
		if t.K == types.Int {
			return int64(int32(uint32(a) >> (b & mask))), true
		}
		return int64(uint64(a) >> (b & mask)), true
	}
	return nil, false
}

// builtinConsts are the constants of the built-in types' companion
// objects, which constant expressions can use.
var builtinConsts = map[string]any{
	"kotlin/jvm/internal/IntCompanionObject.MIN_VALUE":           int64(-1 << 31),
	"kotlin/jvm/internal/IntCompanionObject.MAX_VALUE":           int64(1<<31 - 1),
	"kotlin/jvm/internal/IntCompanionObject.SIZE_BYTES":          int64(4),
	"kotlin/jvm/internal/IntCompanionObject.SIZE_BITS":           int64(32),
	"kotlin/jvm/internal/LongCompanionObject.MIN_VALUE":          int64(-1 << 63),
	"kotlin/jvm/internal/LongCompanionObject.MAX_VALUE":          int64(1<<63 - 1),
	"kotlin/jvm/internal/LongCompanionObject.SIZE_BYTES":         int64(8),
	"kotlin/jvm/internal/LongCompanionObject.SIZE_BITS":          int64(64),
	"kotlin/jvm/internal/ShortCompanionObject.MIN_VALUE":         int64(-1 << 15),
	"kotlin/jvm/internal/ShortCompanionObject.MAX_VALUE":         int64(1<<15 - 1),
	"kotlin/jvm/internal/ShortCompanionObject.SIZE_BYTES":        int64(2),
	"kotlin/jvm/internal/ShortCompanionObject.SIZE_BITS":         int64(16),
	"kotlin/jvm/internal/ByteCompanionObject.MIN_VALUE":          int64(-1 << 7),
	"kotlin/jvm/internal/ByteCompanionObject.MAX_VALUE":          int64(1<<7 - 1),
	"kotlin/jvm/internal/ByteCompanionObject.SIZE_BYTES":         int64(1),
	"kotlin/jvm/internal/ByteCompanionObject.SIZE_BITS":          int64(8),
	"kotlin/jvm/internal/CharCompanionObject.MIN_VALUE":          int64(0),
	"kotlin/jvm/internal/CharCompanionObject.MAX_VALUE":          int64(0xffff),
	"kotlin/jvm/internal/CharCompanionObject.SIZE_BYTES":         int64(2),
	"kotlin/jvm/internal/CharCompanionObject.SIZE_BITS":          int64(16),
	"kotlin/jvm/internal/CharCompanionObject.MIN_HIGH_SURROGATE": int64(0xd800),
	"kotlin/jvm/internal/CharCompanionObject.MAX_HIGH_SURROGATE": int64(0xdbff),
	"kotlin/jvm/internal/CharCompanionObject.MIN_LOW_SURROGATE":  int64(0xdc00),
	"kotlin/jvm/internal/CharCompanionObject.MAX_LOW_SURROGATE":  int64(0xdfff),
	"kotlin/jvm/internal/CharCompanionObject.MIN_SURROGATE":      int64(0xd800),
	"kotlin/jvm/internal/CharCompanionObject.MAX_SURROGATE":      int64(0xdfff),
}

// constRef returns the value of const property p, or of a constant
// field from the class path.
func (ev evaluator) constRef(p *types.VarSym, depth int) (any, bool) {
	if p != nil && p.Constant != nil {
		return p.Constant, true // a Java constant, or a compiled Kotlin one
	}
	if p == nil || !p.Const {
		return nil, false
	}
	pd, ok := p.Decl.(*syntax.PropDecl)
	if !ok {
		return nil, false
	}
	return ev.of(pd.Init, depth+1)
}

func (ev evaluator) constBinary(e *syntax.Binary, depth int) (any, bool) {
	if e.Call != nil {
		return nil, false
	}
	x, ok := ev.of(e.X, depth+1)
	if !ok {
		return nil, false
	}
	y, ok := ev.of(e.Y, depth+1)
	if !ok {
		return nil, false
	}
	if e.Op == syntax.PLUS && e.X.Type().K == types.String {
		s, ok := ev.stringOf(y, e.Y.Type())
		if !ok {
			return nil, false
		}
		return cf.JoinSurrogates(x.(string) + s), true
	}
	t := e.Type()
	switch {
	case t.K == types.Float || t.K == types.Double:
		return constArith(e.Op, x, y, t.K == types.Float)
	case t.K == types.Bool:
		return constCompare(e.Op, x, y, e.X.Type(), e.Y.Type())
	}
	a, ok1 := x.(int64)
	b, ok2 := y.(int64)
	if !ok1 || !ok2 {
		return nil, false
	}
	if t.K == types.Char {
		// Char + Int and Char - Int, a Char.
		switch e.Op {
		case syntax.PLUS:
			return int64(uint16(a + b)), true
		case syntax.MINUS:
			return int64(uint16(a - b)), true
		}
		return nil, false
	}
	if t.K != types.Int && t.K != types.Long {
		return nil, false
	}
	switch e.Op {
	case syntax.PLUS:
		return wrap(a+b, t), true
	case syntax.MINUS:
		return wrap(a-b, t), true
	case syntax.STAR:
		return wrap(a*b, t), true
	case syntax.SLASH:
		if b != 0 {
			return wrap(a/b, t), true // Go truncates, and wraps MIN_VALUE / -1, as the JVM does
		}
	case syntax.PERCENT:
		if b != 0 {
			return a % b, true
		}
	}
	return nil, false
}

// constArith computes Float or, unless float, Double arithmetic of
// constants x and y, either of which may be an integer, as the JVM does:
// in 32 bits for a Float.
func constArith(op syntax.Kind, x, y any, float bool) (any, bool) {
	a, ok1 := asFloat(x)
	b, ok2 := asFloat(y)
	if !ok1 || !ok2 {
		return nil, false
	}
	if float {
		a, b = float64(float32(a)), float64(float32(b))
	}
	var v float64
	switch op {
	case syntax.PLUS:
		v = a + b
	case syntax.MINUS:
		v = a - b
	case syntax.STAR:
		v = a * b
	case syntax.SLASH:
		v = a / b
	case syntax.PERCENT:
		v = math.Mod(a, b) // exact, so a Float's needs no rounding before its own
	default:
		return nil, false
	}
	if float {
		return float32(v), true // float32 operands' sum, difference, product and quotient round once
	}
	return v, true
}

// asFloat returns a numeric constant as a float64: an integer's exactly
// for the values an Int holds.
func asFloat(v any) (float64, bool) {
	switch v := v.(type) {
	case float64:
		return v, true
	case float32:
		return float64(v), true
	case int64:
		return float64(v), true
	}
	return 0, false
}

// constCompare computes a comparison of constants x and y, of types xt
// and yt, or && and || of Booleans, a Boolean's value 0 or 1.
func constCompare(op syntax.Kind, x, y any, xt, yt types.Type) (any, bool) {
	b := func(v bool) (any, bool) {
		if v {
			return int64(1), true
		}
		return int64(0), true
	}
	if xt.K == types.Bool && yt.K == types.Bool {
		a, c := x.(int64), y.(int64)
		switch op {
		case syntax.AND:
			return a & c, true
		case syntax.OR:
			return a | c, true
		case syntax.EQ:
			return b(a == c)
		case syntax.NE:
			return b(a != c)
		}
		return nil, false
	}
	if xt.K == types.String || yt.K == types.String || xt.N || yt.N {
		return nil, false
	}
	if _, ok := x.(int64); ok {
		if _, ok := y.(int64); ok {
			a, c := x.(int64), y.(int64)
			switch op {
			case syntax.EQ:
				return b(a == c)
			case syntax.NE:
				return b(a != c)
			case syntax.LT:
				return b(a < c)
			case syntax.GT:
				return b(a > c)
			case syntax.LE:
				return b(a <= c)
			case syntax.GE:
				return b(a >= c)
			}
			return nil, false
		}
	}
	a, ok1 := asFloat(x)
	c, ok2 := asFloat(y)
	if !ok1 || !ok2 {
		return nil, false
	}
	// As kotlinc evaluates them: by Double.compare's total order, where
	// -0.0 is less than 0.0, and NaN equal to itself and greater than any
	// other value, rather than as the JVM compares them at run time.
	switch cmp := javaCompare(a, c); op {
	case syntax.EQ:
		return b(cmp == 0)
	case syntax.NE:
		return b(cmp != 0)
	case syntax.LT:
		return b(cmp < 0)
	case syntax.GT:
		return b(cmp > 0)
	case syntax.LE:
		return b(cmp <= 0)
	case syntax.GE:
		return b(cmp >= 0)
	}
	return nil, false
}

// javaCompare compares a and b as Java's Double.compare does.
func javaCompare(a, b float64) int {
	switch {
	case a < b:
		return -1
	case a > b:
		return 1
	}
	// Equal, a zero of each sign, or NaN: by doubleToLongBits.
	bits := func(v float64) int64 {
		if math.IsNaN(v) {
			return 0x7ff8000000000000
		}
		return int64(math.Float64bits(v))
	}
	return cmp.Compare(bits(a), bits(b))
}

// wrap truncates an Int's value to 32 bits.
func wrap(v int64, t types.Type) int64 {
	if t.K == types.Int {
		return int64(int32(v))
	}
	return v
}

// constString returns a constant as a string template shows it, for the
// types whose text kc computes as the JVM does.
func constString(v any, t types.Type) (string, bool) {
	switch t.K {
	case types.String:
		s, ok := v.(string)
		return s, ok
	case types.Int, types.Long, types.Short, types.Byte:
		i, ok := v.(int64)
		return strconv.FormatInt(i, 10), ok
	case types.Char:
		i, ok := v.(int64)
		return string(cf.AppendChar(nil, rune(i))), ok
	case types.Bool:
		i, ok := v.(int64)
		return strconv.FormatBool(i != 0), ok
	case types.Float:
		f, ok := v.(float32)
		return javaFloatString(float64(f), 32), ok
	case types.Double:
		f, ok := v.(float64)
		return javaFloatString(f, 64), ok
	}
	return "", false
}

// javaFloatString returns a Float's (bits 32) or a Double's value as
// Java's Float.toString and Double.toString show it: the shortest decimal
// that rounds to it, plain from 10^-3 up to 10^7, and otherwise as
// d.dddE<exponent>, with at least one digit after the point.
func javaFloatString(v float64, bits int) string {
	switch {
	case math.IsNaN(v):
		return "NaN"
	case math.IsInf(v, 1):
		return "Infinity"
	case math.IsInf(v, -1):
		return "-Infinity"
	case v == 0:
		if math.Signbit(v) {
			return "-0.0"
		}
		return "0.0"
	}
	s := strconv.FormatFloat(v, 'e', -1, bits) // -d.ddde±XX
	sign := ""
	if s[0] == '-' {
		sign, s = "-", s[1:]
	}
	mant, exp, _ := strings.Cut(s, "e")
	e, _ := strconv.Atoi(exp)
	digits := strings.Replace(mant, ".", "", 1)
	if a := math.Abs(v); a >= 1e-3 && a < 1e7 {
		if e >= 0 {
			for len(digits) <= e {
				digits += "0"
			}
			frac := digits[e+1:]
			if frac == "" {
				frac = "0"
			}
			return sign + digits[:e+1] + "." + frac
		}
		return sign + "0." + strings.Repeat("0", -e-1) + digits
	}
	frac := digits[1:]
	if frac == "" {
		frac = "0"
	}
	return sign + digits[:1] + "." + frac + "E" + strconv.Itoa(e)
}

// ConstValue returns the value of a constant expression of the program,
// as annotation arguments are computed: Int, Long, Char, Byte, Short and
// Boolean values are int64s, Doubles float64s, Floats float32s and
// Strings strings.
func ConstValue(e syntax.Expr) (any, bool) { return constOf(e, 0) }

// intLit pushes integer literal x as its type stores it: a ULong's bits,
// and a UByte's or UShort's truncated, as 255u is the UByte stored as the
// byte -1.
func (g *gen) intLit(x *syntax.IntLit) {
	switch types.Repr(x.T).K {
	case types.Long:
		g.code.Lconst(x.Val) // also a ULong's bits
	case types.Byte:
		g.code.Iconst(int32(int8(x.Val)))
	case types.Short:
		g.code.Iconst(int32(int16(x.Val)))
	default:
		g.code.Iconst(int32(x.Val))
	}
}

// literalArithLong returns the value of arithmetic of integer literals
// that is a Long because a Long is expected, val n: Long = 2147483647 + 1,
// which kotlinc computes as Ints, overflowing as they do, and widens.
func literalArithLong(x *syntax.Binary) (int64, bool) {
	if x.T.K != types.Long || x.OpType.K != types.Long {
		return 0, false
	}
	v, ok := literalInt(x, 0)
	return int64(v), ok
}

// literalCallLong returns the value of an operator function of integer
// literals called by name that is a Long because a Long is expected,
// val n: Long = 2147483647.plus(1) or 1.shl(40), which kotlinc also
// computes as Ints and widens.
func literalCallLong(x *syntax.Call) (int64, bool) {
	if x.T.K != types.Long || x.T.N || x.Builtin != types.OperatorFun && x.Builtin != types.Bitwise {
		return 0, false
	}
	v, ok := literalInt(x, 0)
	return int64(v), ok
}

// literalUnaryLong returns the value of -x or +x, for arithmetic of
// integer literals x, that is a Long because a Long is expected, val n:
// Long = -(1 shl 31), which kotlinc computes as Ints too: -2147483648.
func literalUnaryLong(x *syntax.Unary) (int64, bool) {
	if x.T.K != types.Long || x.T.N || x.Call != nil || x.Op != syntax.MINUS && x.Op != syntax.PLUS {
		return 0, false
	}
	v, ok := literalInt(x, 0)
	return int64(v), ok
}

// literalInt computes arithmetic of integer literals without a type of
// their own, Int-sized, as Ints: of operators, and of the operator
// functions called by name, 2.plus(1) or 1.shl(3).
func literalInt(e syntax.Expr, depth int) (int32, bool) {
	if depth > 64 {
		return 0, false
	}
	switch e := e.(type) {
	case *syntax.IntLit:
		if e.Long || e.Unsigned {
			return 0, false
		}
		return int32(e.Val), true
	case *syntax.Unary:
		if e.Call != nil {
			return 0, false
		}
		v, ok := literalInt(e.X, depth+1)
		switch e.Op {
		case syntax.MINUS:
			return -v, ok
		case syntax.PLUS:
			return v, ok
		}
	case *syntax.Binary:
		if e.Call != nil {
			return 0, false
		}
		a, ok1 := literalInt(e.X, depth+1)
		b, ok2 := literalInt(e.Y, depth+1)
		if !ok1 || !ok2 {
			return 0, false
		}
		switch e.Op {
		case syntax.PLUS:
			return a + b, true
		case syntax.MINUS:
			return a - b, true
		case syntax.STAR:
			return a * b, true
		case syntax.SLASH:
			if b != 0 {
				if b == -1 {
					return -a, true // MinInt32 / -1 wraps, as the JVM's
				}
				return a / b, true
			}
		case syntax.PERCENT:
			if b != 0 {
				if b == -1 {
					return 0, true
				}
				return a % b, true
			}
		}
	case *syntax.Checked:
		return literalInt(e.X, depth+1)
	case *syntax.Call:
		m, ok := e.Fun.(*syntax.Member)
		if !ok || m.Safe || e.Builtin != types.OperatorFun && e.Builtin != types.Bitwise || len(e.Args) > 1 {
			return 0, false
		}
		a, ok := literalInt(m.X, depth+1)
		if !ok {
			return 0, false
		}
		if len(e.Args) == 0 {
			switch m.Name {
			case "unaryPlus":
				return a, true
			case "unaryMinus":
				return -a, true
			case "inv":
				return ^a, true
			}
			return 0, false
		}
		b, ok := literalInt(e.Args[0], depth+1)
		if !ok {
			return 0, false
		}
		switch m.Name {
		case "plus", "minus", "times", "div", "rem":
			op := map[string]syntax.Kind{"plus": syntax.PLUS, "minus": syntax.MINUS, "times": syntax.STAR, "div": syntax.SLASH, "rem": syntax.PERCENT}[m.Name]
			bin := &syntax.Binary{Op: op, X: &syntax.IntLit{Val: int64(a)}, Y: &syntax.IntLit{Val: int64(b)}}
			return literalInt(bin, depth+1)
		case "and":
			return a & b, true
		case "or":
			return a | b, true
		case "xor":
			return a ^ b, true
		case "shl":
			return a << (b & 31), true
		case "shr":
			return a >> (b & 31), true
		case "ushr":
			return int32(uint32(a) >> (b & 31)), true
		}
	}
	return 0, false
}

// objectQualifier reports whether x names an object, as O or a.b.O, or
// a class's companion object by its class, which reading a const
// through doesn't evaluate.
func objectQualifier(x syntax.Expr) bool {
	switch x := x.(type) {
	case *syntax.Ident:
		return x.Object != nil && x.Sym == nil
	case *syntax.Member:
		return x.Object != nil
	}
	return false
}
