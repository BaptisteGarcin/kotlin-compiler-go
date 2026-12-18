package codegen

import (
	"slices"
	"strings"

	cf "github.com/barteo/kotlin-compiler-go/internal/classfile"
	"github.com/barteo/kotlin-compiler-go/internal/kmeta"
	"github.com/barteo/kotlin-compiler-go/internal/syntax"
	"github.com/barteo/kotlin-compiler-go/internal/types"
)

// A whenCase is a constant that a condition of a when compares the
// subject with, as a key of the switch kotlinc's SwitchGenerator makes
// of it, and the branch it selects.
type whenCase struct {
	key    int32  // an Int, a Char's code, or an enum entry's index in a $WhenMappings array
	str    string // a String
	null   bool   // the null literal, of a String? subject
	branch int
}

// whenSwitch generates the conditions of when x, whose subject's value
// is in its local, or, for an enum subject, whose entry's index in the
// class's $WhenMappings array is in local ord, as a tableswitch or
// lookupswitch, as kotlinc does where every condition compares the
// subject with a constant of its type: an Int, a Char or a String. A when
// without a subject that compares one local with constants is one too.
// It generates the branches' bodies, each with body and a jump to end,
// and leaves the code at the default case, where the else branch runs;
// it reports false, generating nothing, if the when isn't such a switch,
// or kotlinc finds the switch not worth it.
func (g *gen) whenSwitch(x *syntax.When, ord int, body func(int, *syntax.Block), end *cf.Label) bool {
	cases, isString, load, ok := g.switchCases(x, ord)
	if !ok {
		return false
	}
	var labels []*cf.Label // by branch: nil if no case selects it
	reached := map[int]bool{}
	for _, c := range cases {
		reached[c.branch] = true
	}
	for i := range x.Branches {
		if reached[i] {
			labels = append(labels, cf.NewLabel())
		} else {
			labels = append(labels, nil)
		}
	}
	dflt := cf.NewLabel()
	if !isString {
		if len(cases) <= 1 {
			return false // an if is more compact
		}
		keys := make([]int32, len(cases))
		targets := make([]*cf.Label, len(cases))
		for i, c := range cases {
			keys[i], targets[i] = c.key, labels[c.branch]
		}
		load()
		g.intSwitch(keys, targets, dflt)
	} else {
		// The strings by their hash codes, in the order they come.
		var hashes []int32
		buckets := map[int32][]whenCase{}
		var null *cf.Label
		for _, c := range cases {
			if c.null {
				null = labels[c.branch]
				continue
			}
			h := javaHash(c.str)
			if _, ok := buckets[h]; !ok {
				hashes = append(hashes, h)
			}
			buckets[h] = append(buckets[h], c)
		}
		// Hashing traverses the string at least twice: not worth it for
		// two buckets or fewer, but for a literal subject.
		min := 2
		if _, lit := x.Subject.(*syntax.StringLit); lit {
			min = 0
		}
		if len(hashes) <= min {
			return false
		}
		if x.Subject == nil || x.SubjSym.Type.N || x.SubjSym.Type.P {
			load()
			g.code.Jump(cf.IFNULL, cmpOr(null, dflt))
		}
		load()
		g.code.Invoke(cf.INVOKEVIRTUAL, "java/lang/String", "hashCode", "()I")
		targets := make([]*cf.Label, len(hashes))
		for i := range hashes {
			targets[i] = cf.NewLabel()
		}
		g.intSwitch(hashes, targets, dflt)
		for i, h := range hashes {
			g.code.Place(targets[i])
			for _, c := range buckets[h] {
				load()
				g.code.Sconst(c.str)
				g.code.Invoke(cf.INVOKEVIRTUAL, "java/lang/String", "equals", "(Ljava/lang/Object;)Z")
				g.code.Jump(cf.IFNE, labels[c.branch])
			}
			g.code.Jump(cf.GOTO, dflt)
		}
	}
	for i, br := range x.Branches {
		if labels[i] == nil {
			continue
		}
		g.code.Place(labels[i])
		body(i, br.Body)
		g.code.Jump(cf.GOTO, end)
	}
	g.code.Place(dflt)
	return true
}

// cmpOr returns l, or d if l is nil.
func cmpOr(l, d *cf.Label) *cf.Label {
	if l != nil {
		return l
	}
	return d
}

// intSwitch switches on the int on the stack: keys, distinct, to targets,
// and others to dflt. As kotlinc, it emits a lookupswitch where a
// tableswitch would take more than twice its entries.
func (g *gen) intSwitch(keys []int32, targets []*cf.Label, dflt *cf.Label) {
	idx := make([]int, len(keys))
	for i := range idx {
		idx[i] = i
	}
	slices.SortFunc(idx, func(a, b int) int {
		switch {
		case keys[a] < keys[b]:
			return -1
		case keys[a] > keys[b]:
			return 1
		}
		return 0
	})
	lo, hi := int64(keys[idx[0]]), int64(keys[idx[len(idx)-1]])
	if span := hi - lo + 1; span > 2*int64(len(keys)) {
		ks := make([]int32, len(keys))
		ts := make([]*cf.Label, len(keys))
		for i, j := range idx {
			ks[i], ts[i] = keys[j], targets[j]
		}
		g.code.LookupSwitch(dflt, ks, ts)
		return
	}
	ts := make([]*cf.Label, hi-lo+1)
	for i := range ts {
		ts[i] = dflt
	}
	for i, k := range keys {
		ts[int64(k)-lo] = targets[i]
	}
	g.code.TableSwitch(int32(lo), dflt, ts)
}

// switchCases returns the cases of when x if kotlinc's SwitchGenerator
// would make a switch of it, without the repeated constants, which only
// the first of selects its branch, whether they are Strings, and a
// function that loads the int or String switched on. See whenSwitch.
func (g *gen) switchCases(x *syntax.When, ord int) (cases []whenCase, isString bool, load func(), ok bool) {
	var t types.Type // the subject's type
	var subjectless *types.VarSym
	if x.Subject != nil {
		subj := x.SubjSym
		t = subj.Type
		load = func() { g.code.Local(loadOp(subj.Type), g.slot(subj)) }
		if ord >= 0 {
			t = types.IntType
			load = func() { g.code.Local(cf.ILOAD, ord) }
		} else if subj.UnitLocal() {
			return nil, false, nil, false
		}
	}
	var enum *types.ClassSym
	if ord >= 0 {
		enum = x.SubjSym.Type.C
	}
	switch {
	case x.Subject == nil:
	case ord >= 0, t.K == types.Int && !t.N && !t.P, t.K == types.Char && !t.N && !t.P:
	case t.K == types.String:
		isString = true
	default:
		return nil, false, nil, false
	}
	seenInt := map[int32]bool{}
	seenStr := map[string]bool{}
	seenNull := false
	conds := 0
	for i, br := range x.Branches {
		if br.Guard != nil {
			return nil, false, nil, false
		}
		if br.Else {
			break
		}
		for j := range br.Conds {
			c := &br.Conds[j]
			if c.X == nil || c.In || c.NotIn || c.Is || c.NotIs || c.SubjType.K != types.Invalid {
				return nil, false, nil, false
			}
			conds++
			e := c.X
			if x.Subject == nil {
				// v == constant, of one local v.
				b, ok := e.(*syntax.Binary)
				if !ok || b.Op != syntax.EQ || b.Paren {
					return nil, false, nil, false
				}
				id, ok := b.X.(*syntax.Ident)
				if !ok || id.Sym == nil || id.Sym.Kind != types.Local && id.Sym.Kind != types.Param || id.Sym.Mutable && id.Sym.Captured {
					return nil, false, nil, false
				}
				if subjectless == nil {
					subjectless = id.Sym
					t = id.Sym.Type
					switch {
					case t.K == types.Int && !t.N && !t.P, t.K == types.Char && !t.N && !t.P:
					case t.K == types.String:
						isString = true
					default:
						return nil, false, nil, false
					}
					load = func() { g.expr(id) }
				} else if id.Sym != subjectless {
					return nil, false, nil, false
				}
				e = b.Y
			}
			if enum != nil {
				k, ok := enumKey(e, enum, g.enumIndex)
				if !ok {
					return nil, false, nil, false
				}
				if !seenInt[k] {
					seenInt[k] = true
					cases = append(cases, whenCase{key: k, branch: i})
				}
				continue
			}
			if _, ok := e.(*syntax.NullLit); ok {
				if !isString {
					return nil, false, nil, false
				}
				if !seenNull {
					seenNull = true
					cases = append(cases, whenCase{null: true, branch: i})
				}
				continue
			}
			if e.Type().K != t.K || e.Type().N {
				return nil, false, nil, false
			}
			v, ok := constOf(e, 0)
			if !ok {
				return nil, false, nil, false
			}
			if isString {
				s, ok := v.(string)
				if !ok {
					return nil, false, nil, false
				}
				if !seenStr[s] {
					seenStr[s] = true
					cases = append(cases, whenCase{str: s, branch: i})
				}
				continue
			}
			n, ok := v.(int64)
			if !ok {
				return nil, false, nil, false
			}
			if !seenInt[int32(n)] {
				seenInt[int32(n)] = true
				cases = append(cases, whenCase{key: int32(n), branch: i})
			}
		}
	}
	if conds == 0 {
		return nil, false, nil, false
	}
	return cases, isString, load, true
}

// whenMappings are the $WhenMappings class of the class owner: an array
// for each enum whose entries a when in its code switches on, which maps
// their ordinals to indices, as kotlinc's MappedEnumWhenLowering makes,
// so that a when needn't be recompiled when the enum's entries change.
type whenMappings struct {
	owner string
	enums []*types.ClassSym // the arrays, $EnumSwitchMapping$0, ...
	// entries are the entries each enum's array maps, whose indices are
	// 1, 2, ... in order.
	entries map[*types.ClassSym][]string
	// publicABI is set when an inline function that other modules copy
	// uses the class.
	publicABI bool
}

// field returns the field of enum's array, which it adds if needed.
func (m *whenMappings) field(enum *types.ClassSym) string {
	i := slices.Index(m.enums, enum)
	if i < 0 {
		i = len(m.enums)
		m.enums = append(m.enums, enum)
	}
	return "$EnumSwitchMapping$" + itoa(i)
}

// index returns the index of entry of enum, which it adds if needed.
func (m *whenMappings) index(enum *types.ClassSym, entry string) int32 {
	m.field(enum)
	es := m.entries[enum]
	if i := slices.Index(es, entry); i >= 0 {
		return int32(i + 1)
	}
	m.entries[enum] = append(es, entry)
	return int32(len(es) + 1)
}

// mappingsOwner returns the class whose $WhenMappings the code being
// generated uses: the class it is in, as kotlinc's lowering finds it, or
// "" if there is none.
func (g *gen) mappingsOwner() string {
	if g.cls == nil {
		return ""
	}
	// kotlinc moves interfaces' bodies to DefaultImpls after it.
	return strings.TrimSuffix(g.cls.Name, "$DefaultImpls")
}

// mappings returns the $WhenMappings of the class the code being
// generated is in. Made the first time, they map, in the order kotlinc's
// lowering does, the entries of the class's whens: its declarations', in
// the order they are declared, each's whens after those in them.
func (g *gen) mappings() *whenMappings {
	owner := g.mappingsOwner()
	if m := g.shared.whenMaps[owner]; m != nil {
		return m
	}
	if g.shared.whenMaps == nil {
		g.shared.whenMaps = map[string]*whenMappings{}
	}
	m := &whenMappings{owner: owner, entries: map[*types.ClassSym][]string{}}
	g.shared.whenMaps[owner] = m
	g.shared.whenOrder = append(g.shared.whenOrder, owner)
	for _, root := range g.whenRoots(owner) {
		postWhens(root, func(x *syntax.When) {
			if enum := mappedEnum(x); enum != nil {
				m.register(x, enum)
			}
		})
	}
	return m
}

// register maps the entries that when x's conditions name, in order.
func (m *whenMappings) register(x *syntax.When, enum *types.ClassSym) {
	m.field(enum)
	for _, br := range x.Branches {
		for _, c := range br.Conds {
			if c.X == nil {
				continue
			}
			if v := entryOf(c.X); v != nil && v.Owner == enum {
				m.index(enum, v.Name)
			}
		}
	}
}

// enumIndex returns the index of entry of enum in the $WhenMappings of
// the code being generated.
func (g *gen) enumIndex(enum *types.ClassSym, entry string) int32 {
	return g.mappings().index(enum, entry)
}

// enumKey returns the key of a when's condition e of an enum subject
// whose ordinal is mapped: index's of an entry of enum, or -1 for
// null. It reports false for others.
func enumKey(e syntax.Expr, enum *types.ClassSym, index func(*types.ClassSym, string) int32) (int32, bool) {
	if _, ok := e.(*syntax.NullLit); ok {
		return -1, true
	}
	if v := entryOf(e); v != nil && v.Owner == enum {
		return index(enum, v.Name), true
	}
	return 0, false
}

// entryOf returns the enum entry that x reads, E.A or A imported, or nil.
func entryOf(x syntax.Expr) *types.VarSym {
	var v *types.VarSym
	switch x := x.(type) {
	case *syntax.Ident:
		if x.Sym == nil && x.Member != nil {
			return entryOf(x.Member)
		}
		v = x.Sym
	case *syntax.Member:
		v = x.Field
		if v == nil {
			v = x.Prop
		}
	}
	if v == nil || v.Kind != types.Static || v.Owner == nil {
		return nil
	}
	v.Owner.Ensure()
	if slices.Contains(v.Owner.Entries, v.Name) {
		return v
	}
	return nil
}

// mappedEnum returns the enum class of the subject of when x if kotlinc's
// EnumWhenLowering compares its ordinal, mapped through $WhenMappings,
// rather than the subject: if no condition compares it with a call (in
// does, and is doesn't), and one compares it with an entry of its class
// or null. It returns nil otherwise.
func mappedEnum(x *syntax.When) *types.ClassSym {
	if x.Subject == nil || x.SubjSym == nil {
		return nil
	}
	t := x.SubjSym.Type
	if t.K != types.Class || t.C == nil {
		return nil
	}
	enum := t.C
	enum.Ensure()
	if enum.Super == nil || enum.Super.Name != "java/lang/Enum" {
		return nil
	}
	mapped := false
	for _, br := range x.Branches {
		for _, c := range br.Conds {
			if c.Is || c.NotIs {
				continue
			}
			if c.In || c.NotIn || c.X == nil {
				return nil
			}
			switch e := c.X.(type) {
			case *syntax.NullLit:
				mapped = true
			case *syntax.This:
			case *syntax.Ident:
				if v := entryOf(e); v != nil {
					mapped = mapped || v.Owner == enum
				} else if e.Sym == nil || e.Sym.Kind != types.Local && e.Sym.Kind != types.Param {
					return nil
				}
			case *syntax.Member:
				v := entryOf(e)
				if v == nil {
					return nil
				}
				mapped = mapped || v.Owner == enum
			default:
				return nil
			}
		}
	}
	if !mapped {
		return nil
	}
	return enum
}

// enumOrdinal stores, in a new local, the index that the $WhenMappings
// array of the class being generated maps the ordinal of when x's
// subject, of enum class enum, to, or -1 if the subject is null. It
// returns the local.
func (g *gen) enumOrdinal(x *syntax.When, enum *types.ClassSym) int {
	m := g.mappings()
	m.register(x, enum)
	if g.publicInline {
		m.publicABI = true
	}
	subj := x.SubjSym
	g.code.Local(cf.ALOAD, g.slot(subj))
	done := cf.NewLabel()
	if subj.Type.N {
		nonNull := cf.NewLabel()
		g.code.Op(cf.DUP)
		g.code.Jump(cf.IFNONNULL, nonNull)
		g.code.Op(cf.POP)
		g.code.Iconst(-1)
		g.code.Jump(cf.GOTO, done)
		g.code.Place(nonNull)
	}
	g.code.FieldInsn(cf.GETSTATIC, m.owner+"$WhenMappings", m.field(enum), "[I")
	g.code.Op(cf.SWAP)
	g.code.Invoke(cf.INVOKEVIRTUAL, enum.Name, "ordinal", "()I")
	g.code.Op(cf.IALOAD)
	g.code.Place(done)
	ord := g.code.AllocLocal("I")
	g.code.Local(cf.ISTORE, ord)
	return ord
}

// whenRoots returns the declarations of class owner of the file, in the
// order they are declared, whose whens its $WhenMappings maps.
func (g *gen) whenRoots(owner string) []any {
	var roots []any
	if owner == g.file.Class() {
		for _, d := range g.file.Decls {
			if _, ok := d.(*syntax.ClassDecl); !ok {
				roots = append(roots, d)
			}
		}
		return roots
	}
	var find func(cd *syntax.ClassDecl) *syntax.ClassDecl
	find = func(cd *syntax.ClassDecl) *syntax.ClassDecl {
		if cd.Sym != nil && cd.Sym.Name == owner {
			return cd
		}
		for _, m := range cd.Members {
			if nd, ok := m.(*syntax.ClassDecl); ok {
				if r := find(nd); r != nil {
					return r
				}
			}
		}
		for _, e := range cd.Entries {
			if e.Body != nil {
				if r := find(e.Body); r != nil {
					return r
				}
			}
		}
		return nil
	}
	var cd *syntax.ClassDecl
	for _, d := range g.file.Decls {
		if c, ok := d.(*syntax.ClassDecl); ok {
			if cd = find(c); cd != nil {
				break
			}
		}
	}
	if cd == nil {
		for _, c := range g.file.Anon {
			if cd = find(c); cd != nil {
				break
			}
		}
	}
	if cd == nil {
		return nil
	}
	for _, p := range cd.CtorParams {
		roots = append(roots, p.Default)
	}
	for _, s := range cd.Supers {
		if s.Call != nil {
			roots = append(roots, s.Call)
		}
		roots = append(roots, s.Delegate)
	}
	for _, e := range cd.Entries {
		if e.Call != nil {
			roots = append(roots, e.Call)
		}
	}
	for _, m := range cd.Members {
		if _, ok := m.(*syntax.ClassDecl); !ok {
			roots = append(roots, m)
		}
	}
	return roots
}

// postWhens calls f for the whens in declaration or code n, each after
// those in it, but not those of classes of their own: local classes,
// objects and suspend lambdas.
func postWhens(n any, f func(*syntax.When)) {
	switch d := n.(type) {
	case nil:
		return
	case *syntax.FunDecl:
		if d == nil {
			return
		}
		for _, p := range d.Params {
			postWhens(p.Default, f)
		}
		if d.Body != nil {
			postWhens(d.Body, f)
		}
		postWhens(d.ExprBody, f)
		return
	case *syntax.PropDecl:
		if d == nil {
			return
		}
		postWhens(d.Init, f)
		if d.BackingField != nil {
			postWhens(d.BackingField.Init, f)
		}
		if d.Field != nil {
			postWhens(d.Field, f)
		}
		postWhens(d.Getter, f)
		postWhens(d.Setter, f)
		return
	case *syntax.InitBlock:
		if d.Body != nil {
			postWhens(d.Body, f)
		}
		return
	case *syntax.SecondaryCtor:
		for _, p := range d.Params {
			postWhens(p.Default, f)
		}
		if d.Delegation != nil {
			postWhens(d.Delegation, f)
		}
		if d.Body != nil {
			postWhens(d.Body, f)
		}
		return
	case syntax.Expr:
		if d == nil || isNilExpr(d) {
			return
		}
	case *syntax.Block:
		if d == nil {
			return
		}
	case syntax.Stmt:
	default:
		return
	}
	syntax.Inspect(n, func(m any) bool {
		switch m := m.(type) {
		case *syntax.When:
			if m != n {
				postWhens(m, f)
				return false
			}
		case *syntax.Lambda:
			if m.Class != "" || m.SerialClass != "" {
				return false
			}
		}
		return true
	})
	if x, ok := n.(*syntax.When); ok {
		f(x)
	}
}

// isNilExpr reports whether x is a typed nil pointer of the kinds that
// declarations leave nil.
func isNilExpr(x syntax.Expr) bool {
	switch x := x.(type) {
	case *syntax.Call:
		return x == nil
	case *syntax.Lambda:
		return x == nil
	case *syntax.Ident:
		return x == nil
	}
	return false
}

// writeWhenMappings writes the $WhenMappings classes of the file's
// classes, as kotlinc does: an int array for each enum, mapping the
// ordinal of each entry that whens name to its index, from 1, or to 0 for
// others; an entry missing at run time, of another version of its enum,
// is left out.
func (g *gen) writeWhenMappings(out []Output) []Output {
	for _, owner := range g.shared.whenOrder {
		m := g.shared.whenMaps[owner]
		if len(m.enums) == 0 {
			continue
		}
		name := owner + "$WhenMappings"
		c := g.newClass(cf.AccPublic|cf.AccFinal|cf.AccSuper|cf.AccSynthetic, name, "java/lang/Object")
		c.SourceFile = g.file.Path[strings.LastIndexByte(g.file.Path, '/')+1:]
		sg := &gen{file: g.file, shared: g.shared, noLines: 1, cls: c}
		for i := range m.enums {
			c.AddField(cf.AccPublic|cf.AccStatic|cf.AccFinal|cf.AccSynthetic, "$EnumSwitchMapping$"+itoa(i), "[I")
		}
		sg.code = c.NewMethod(cf.AccStatic, "<clinit>", "()V")
		arr := sg.code.AllocLocal("[I")
		for i, enum := range m.enums {
			sg.code.Invoke(cf.INVOKESTATIC, enum.Name, "values", "()[L"+enum.Name+";")
			sg.code.Op(cf.ARRAYLENGTH)
			sg.code.NewArray(cf.TInt)
			sg.code.Local(cf.ASTORE, arr)
			for j, entry := range m.entries[enum] {
				snap := sg.code.Snapshot()
				start := sg.code.Pos()
				sg.code.Op(cf.NOP)
				sg.code.Local(cf.ALOAD, arr)
				sg.code.FieldInsn(cf.GETSTATIC, enum.Name, entry, "L"+enum.Name+";")
				sg.code.Invoke(cf.INVOKEVIRTUAL, enum.Name, "ordinal", "()I")
				sg.code.Iconst(int32(j + 1))
				sg.code.Op(cf.IASTORE)
				end := sg.code.Pos()
				next := cf.NewLabel()
				sg.code.Jump(cf.GOTO, next)
				h := cf.NewLabel()
				sg.code.Catch(snap, [][2]int{{start, end}}, h, "java/lang/NoSuchFieldError")
				sg.code.Place(h)
				sg.code.Op(cf.POP)
				sg.code.Place(next)
			}
			sg.code.Local(cf.ALOAD, arr)
			sg.code.FieldInsn(cf.PUTSTATIC, name, "$EnumSwitchMapping$"+itoa(i), "[I")
		}
		sg.code.Op(cf.RETURN)
		sg.check()
		h := kmeta.Header{K: kmeta.KindSynthetic, MV: kmeta.Version, XI: kmeta.XI | kmeta.XINoReflect | 1024}
		if m.publicABI {
			h.XI |= kmeta.XIPublicABI
		}
		g.annotateMeta(c, h)
		g.shared.classes[name] = c
		out = append(out, Output{Name: name})
	}
	return out
}

// whenMappingsEntries adds the InnerClasses entries of the $WhenMappings
// classes: each is nested in its owner, in whose entries it is too.
func (g *gen) whenMappingsEntries() {
	for _, owner := range g.shared.whenOrder {
		name := owner + "$WhenMappings"
		c := g.shared.classes[name]
		if c == nil {
			continue
		}
		e := cf.InnerClassEntry{Inner: name, Outer: owner, Simple: "WhenMappings", Access: cf.AccPublic | cf.AccStatic | cf.AccFinal | cf.AccSynthetic}
		if oc := g.shared.classes[owner]; oc != nil {
			// The owner's own entries, which name it and the classes it
			// is nested in.
			for _, oe := range oc.InnerClasses {
				if oe.Inner == owner || strings.HasPrefix(owner, oe.Inner+"$") {
					c.InnerClasses = append(c.InnerClasses, oe)
				}
			}
			oc.InnerClasses = append(oc.InnerClasses, e)
		}
		c.InnerClasses = append(c.InnerClasses, e)
	}
}

// isEnumKey reports whether when condition e compares an enum subject of
// class enum, whose ordinal is mapped, by its key: see enumKey.
func isEnumKey(e syntax.Expr, enum *types.ClassSym) bool {
	_, ok := enumKey(e, enum, func(*types.ClassSym, string) int32 { return 0 })
	return ok
}
