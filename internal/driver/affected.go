package driver

import (
	"hash/fnv"
	"io"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/barteo/kotlin-compiler-go/internal/lower"
	"github.com/barteo/kotlin-compiler-go/internal/syntax"
	"github.com/barteo/kotlin-compiler-go/internal/types"
	"github.com/barteo/kotlin-compiler-go/psi"
)

// Which files an edit of declarations affects. What a file compiles to
// depends on the declarations of other files that its code reaches, and
// it reaches each by a name it writes: of the declaration itself, or of
// one whose signature mentions it. So the names of the declarations that
// changed are followed: a declaration whose signature mentions one, as
// the type of a parameter or in the expression its own omitted type
// comes from, is taken to have changed too, until no more are found, and
// the files that write one of the names, whatever it names there, are
// compiled again. What code uses without writing its name is taken to
// be used everywhere (conventions), or followed by itself: a class's
// members by the classes that inherit them, and the subclasses that make
// a when exhaustive by their sealed class.

// conventions are the names of functions that code calls without them:
// by operators, for loops, destructuring and delegation, in string
// templates and by ==. Every file may depend on one that changes.
var conventions = map[string]bool{
	"plus": true, "minus": true, "times": true, "div": true, "rem": true, "mod": true, "rangeTo": true, "rangeUntil": true,
	"plusAssign": true, "minusAssign": true, "timesAssign": true, "divAssign": true, "remAssign": true, "modAssign": true,
	"unaryPlus": true, "unaryMinus": true, "not": true, "inc": true, "dec": true, "contains": true, "compareTo": true, "equals": true,
	"hashCode": true, "toString": true, "get": true, "set": true, "invoke": true, "iterator": true, "hasNext": true, "next": true,
	"getValue": true, "setValue": true, "provideDelegate": true, "of": true,
}

func isConvention(name string) bool {
	n, ok := strings.CutPrefix(name, "component")
	return conventions[name] || ok && n != "" && strings.Trim(n, "0123456789") == ""
}

// piece is a declaration of a file that others see: a function, a
// property or a typealias, or a class without its members, which are
// pieces of their own.
type piece struct {
	name  string
	class bool // a class, an object or a typealias
	fun   bool
	outer string // the name of the class it is a member of, or ""
	// whole is set on the members of an annotation class or fun
	// interface, which change it as its header does.
	whole     bool
	companion bool
	sealed    bool
	alias     bool     // a typealias
	supers    []string // the names its supertypes are written with
	// hash is of what others see of it. soft is hash without the
	// expression that its omitted type comes from, if it has one.
	hash, soft uint64
	refs       []string // the names its signature mentions
}

// outline is what a text of a file declares.
type outline struct {
	pieces map[string]*piece // by their paths in the file, with a number for overloads
	header uint64            // the package and the annotations of the file
	// imports are the names imported, and "*" with a package for its
	// star import; aliases the names given to others.
	imports map[string]bool
	aliases []alias
	// supers are the names in the lists of supertypes of the file, those
	// of local classes and object expressions among them, and local the
	// classes declared anywhere in it.
	supers []string
	local  []*piece
}

type alias struct{ of, name string }

// outlineOf returns the outline of a file's text; ok is false if it has
// syntax errors or something not known here.
func outlineOf(path, text string) (o *outline, ok bool) {
	s := psi.Parse(path, text)
	if len(s.Diagnostics()) > 0 {
		return nil, false
	}
	o = &outline{pieces: map[string]*piece{}, imports: map[string]bool{}}
	h := fnv.New64a()
	for c := s.RootNode().FirstChild(); c.Valid(); c = c.NextSibling() {
		switch c.NumericKind() {
		case psi.KindFILE_ANNOTATION_LIST, psi.KindPACKAGE_DIRECTIVE:
			hashTree(h, c, 0, nil)
		case psi.KindIMPORT_LIST:
			for d := c.FirstChild(); d.Valid(); d = d.NextSibling() {
				if d.NumericKind() == psi.KindIMPORT_DIRECTIVE {
					o.addImport(d)
				}
			}
		default:
			if !c.IsTrivia() && !o.add(c, "", nil) {
				return nil, false
			}
		}
	}
	o.header = h.Sum64()
	for id := psi.NodeID(1); int(id) <= s.NodeCount(); id++ {
		switch n := s.Node(id); n.NumericKind() {
		case psi.KindSUPER_TYPE_LIST:
			o.supers = names(o.supers, n, nil)
		case psi.KindCLASS, psi.KindOBJECT_DECLARATION:
			o.local = append(o.local, &piece{name: plain(n.Name()), supers: names(nil, n.ChildKind(psi.KindSUPER_TYPE_LIST), nil)})
		}
	}
	return o, true
}

func plain(name string) string { return strings.Trim(name, "`") }

func (o *outline) addImport(n psi.NodeRef) {
	path := names(nil, n, func(c psi.NodeRef) bool { return c.NumericKind() == psi.KindIMPORT_ALIAS })
	if len(path) == 0 {
		return
	}
	name := path[len(path)-1]
	if a := n.ChildKind(psi.KindIMPORT_ALIAS); a.Valid() {
		as := names(nil, a, nil)
		if len(as) > 0 {
			o.aliases = append(o.aliases, alias{name, as[len(as)-1]})
			name = as[len(as)-1]
		}
	}
	if n.ChildKind(psi.KindMUL).Valid() {
		name = "*"
	}
	// With its path, as another declaration's import by the same name.
	o.imports[name+" "+strings.Join(path, ".")] = true
}

// add adds the declaration n, a member of the classes scope names, the
// innermost of which is outer.
func (o *outline) add(n psi.NodeRef, scope string, outer *piece) bool {
	p := &piece{name: plain(n.Name())}
	if outer != nil {
		p.outer, p.whole = outer.name, outer.whole
	}
	mods := n.ChildKind(psi.KindMODIFIER_LIST)
	h, soft := fnv.New64a(), fnv.New64a()
	switch n.NumericKind() {
	case psi.KindFUN, psi.KindPROPERTY:
		p.fun = n.NumericKind() == psi.KindFUN
		inline := mods.ChildKind(psi.KindINLINE_KEYWORD).Valid()
		for c := n.FirstChild(); c.Valid(); c = c.NextSibling() {
			inline = inline || c.NumericKind() == psi.KindPROPERTY_ACCESSOR && c.ChildKind(psi.KindMODIFIER_LIST).ChildKind(psi.KindINLINE_KEYWORD).Valid()
		}
		if inline {
			// Its calls copy its code, with the numbers of its lines.
			line, _, _ := n.ContainingFile().Position(n.Range().Start)
			io.WriteString(h, strconv.Itoa(line)+n.Text())
			p.hash, p.soft = h.Sum64(), h.Sum64()
			p.refs = names(nil, n, nil)
			break
		}
		isConst := mods.ChildKind(psi.KindCONST_KEYWORD).Valid()
		private := map[psi.NodeRef]bool{} // the expressions others don't see
		omitted := map[psi.NodeRef]bool{} // those that make its type
		expressions(n, isConst, private, omitted)
		skip := func(c psi.NodeRef) bool { return private[c] || lower.SkippedBody(c) }
		hashTree(h, n, 0, skip)
		hashTree(soft, n, 0, func(c psi.NodeRef) bool { return skip(c) || omitted[c] })
		p.hash, p.soft = h.Sum64(), soft.Sum64()
		p.refs = signatureNames(n, skip, false)
	case psi.KindTYPEALIAS:
		p.class, p.alias = true, true
		hashTree(h, n, 0, nil)
		p.hash, p.soft = h.Sum64(), h.Sum64()
		p.refs = names(nil, n, nil)
		p.supers = p.refs
	case psi.KindCLASS, psi.KindOBJECT_DECLARATION:
		p.class = true
		p.companion = mods.ChildKind(psi.KindCOMPANION_KEYWORD).Valid()
		if p.name == "" {
			p.name = "Companion"
		}
		p.sealed = mods.ChildKind(psi.KindSEALED_KEYWORD).Valid()
		annotation := mods.ChildKind(psi.KindANNOTATION_KEYWORD).Valid()
		p.whole = annotation || n.ChildKind(psi.KindFUN_KEYWORD).Valid() || mods.ChildKind(psi.KindFUN_KEYWORD).Valid()
		body := n.ChildKind(psi.KindCLASS_BODY)
		hashTree(h, n, 0, func(c psi.NodeRef) bool { return c == body })
		if annotation {
			// Its instances' classes copy its default values, with the
			// numbers of their lines.
			line, _, _ := n.ContainingFile().Position(n.Range().Start)
			io.WriteString(h, strconv.Itoa(line)+n.Text())
		}
		p.supers = names(nil, n.ChildKind(psi.KindSUPER_TYPE_LIST), nil)
		p.refs = signatureNames(n, func(c psi.NodeRef) bool { return c == body }, annotation)
		inner := scope + p.name + "."
		for c := body.FirstChild(); c.Valid(); c = c.NextSibling() {
			switch c.NumericKind() {
			case psi.KindFUN, psi.KindPROPERTY, psi.KindTYPEALIAS, psi.KindCLASS, psi.KindOBJECT_DECLARATION:
				if !o.add(c, inner, p) {
					return false
				}
			case psi.KindCLASS_INITIALIZER:
			default:
				// Constructors and enum entries, and what isn't known.
				if c.IsTrivia() || c.IsLeaf() {
					continue
				}
				hashTree(h, c, 1, lower.SkippedBody)
				p.refs = append(p.refs, signatureNames(c, lower.SkippedBody, c.NumericKind() != psi.KindSECONDARY_CONSTRUCTOR && c.NumericKind() != psi.KindENUM_ENTRY)...)
			}
		}
		p.hash, p.soft = h.Sum64(), h.Sum64()
	default:
		return false
	}
	if p.name == "" {
		return false
	}
	key := scope + p.name
	for i := 0; ; i++ { // overloads, in order
		k := key + "#" + strconv.Itoa(i)
		if o.pieces[k] == nil {
			o.pieces[k] = p
			return true
		}
	}
}

// expressions adds the expression that is the body or the initial value
// of function or property n, or of an accessor, to private if a type is
// written, so that other files don't see it, and else to omitted.
func expressions(n psi.NodeRef, isConst bool, private, omitted map[psi.NodeRef]bool) {
	named := n.NumericKind() == psi.KindPROPERTY_ACCESSOR
	typed, after := false, false
	for c := n.FirstChild(); c.Valid(); c = c.NextSibling() {
		switch k := c.NumericKind(); {
		case k == psi.KindIDENTIFIER:
			named = true // a type before the name is the receiver's
		case k == psi.KindTYPE_REFERENCE:
			typed = typed || named
		case k == psi.KindEQ:
			after = true
		case k == psi.KindPROPERTY_ACCESSOR:
			after = false
			in := map[psi.NodeRef]bool{}
			expressions(c, false, in, in)
			for e := range in {
				if typed || c.ChildKind(psi.KindTYPE_REFERENCE).Valid() || c.ChildKind(psi.KindSET_KEYWORD).Valid() {
					private[e] = true
				} else {
					omitted[e] = true
				}
			}
		case after && !c.IsTrivia() && !c.IsLeaf():
			if typed && !isConst {
				private[c] = true
			} else if !isConst {
				omitted[c] = true
			}
		}
	}
}

// hashTree writes the tree of n to h, but for whitespace and comments and
// what skip reports, which it only marks.
func hashTree(h io.Writer, n psi.NodeRef, depth int, skip func(psi.NodeRef) bool) {
	if n.IsTrivia() {
		return
	}
	b := strconv.AppendInt(nil, int64(depth), 10)
	b = append(b, ' ')
	if depth > 0 && skip != nil && skip(n) {
		h.Write(append(b, "{}\x00"...))
		return
	}
	b = strconv.AppendUint(b, uint64(n.NumericKind()), 10)
	if n.IsLeaf() {
		b = append(append(b, ':'), n.Text()...)
	}
	h.Write(append(b, 0))
	for c := n.FirstChild(); c.Valid(); c = c.NextSibling() {
		hashTree(h, c, depth+1, skip)
	}
}

// names adds the identifiers in the tree of n, but for what skip reports,
// to out.
func names(out []string, n psi.NodeRef, skip func(psi.NodeRef) bool) []string {
	if !n.Valid() || n.IsTrivia() || skip != nil && skip(n) {
		return out
	}
	if n.IsLeaf() {
		// Any word: a soft keyword may name something too.
		if t := plain(n.Text()); t != "" && (n.NumericKind() == psi.KindIDENTIFIER || isWord(t)) {
			out = append(out, t)
		}
		return out
	}
	for c := n.FirstChild(); c.Valid(); c = c.NextSibling() {
		out = names(out, c, skip)
	}
	return out
}

func isWord(t string) bool {
	return !strings.ContainsFunc(t, func(r rune) bool { return !wordRune(r) })
}

func wordRune(r rune) bool { return r == '_' || unicode.IsLetter(r) || unicode.IsDigit(r) }

// signatureNames returns the names the declaration n mentions but for its
// own, its parameters' and, without defaults, their default values', none
// of which its uses depend on.
func signatureNames(n psi.NodeRef, skip func(psi.NodeRef) bool, defaults bool) []string {
	return names(nil, n, func(c psi.NodeRef) bool {
		if c == n {
			return false
		}
		if skip(c) {
			return true
		}
		p := c.Parent()
		if c.IsLeaf() {
			return c.NumericKind() == psi.KindIDENTIFIER && (p == n || p.NumericKind() == psi.KindVALUE_PARAMETER)
		}
		if p.NumericKind() != psi.KindVALUE_PARAMETER || defaults {
			return false
		}
		return c.NumericKind() != psi.KindMODIFIER_LIST && c.NumericKind() != psi.KindTYPE_REFERENCE
	})
}

// words returns the words of a text, wherever they are.
func words(text string) map[string]struct{} {
	out := map[string]struct{}{}
	start := -1
	for i := 0; i < len(text); {
		r, n := rune(text[i]), 1
		if r >= utf8.RuneSelf {
			r, n = utf8.DecodeRuneInString(text[i:])
		}
		if wordRune(r) {
			if start < 0 {
				start = i
			}
		} else if start >= 0 {
			out[text[start:i]] = struct{}{}
			start = -1
		}
		i += n
	}
	if start >= 0 {
		out[text[start:]] = struct{}{}
	}
	return out
}

// edit follows the names that an edit changes: see affected.
type edit struct {
	// names are those that a file which writes one depends on; supers
	// those of the classes whose members changed, which the classes that
	// inherit them depend on.
	names, supers map[string]bool
	// leaves are the supertypes of the classes added, removed or changed:
	// one that is sealed changes with them.
	leaves     map[string]bool
	everywhere bool // a convention changed
	grown      bool
}

func (e *edit) name(n string) {
	if n != "" && !e.names[n] {
		e.names[n], e.grown = true, true
	}
}

func (e *edit) super(n string) {
	if n != "" && !e.supers[n] {
		e.supers[n], e.grown = true, true
	}
}

func (e *edit) leaf(n string) {
	if n != "" && !e.leaves[n] {
		e.leaves[n], e.grown = true, true
	}
}

// change records that p changed.
func (e *edit) change(p *piece) {
	if p.fun && isConvention(p.name) {
		e.everywhere = true
	}
	e.name(p.name)
	if p.fun {
		// A Kotlin override of a Java getter is read as a property.
		for _, prefix := range []string{"get", "set"} {
			if n, ok := strings.CutPrefix(p.name, prefix); ok && n != "" {
				i := strings.IndexFunc(n, func(r rune) bool { return !unicode.IsUpper(r) })
				if i < 0 {
					i = len(n)
				}
				e.name(strings.ToLower(n[:1]) + n[1:])
				e.name(strings.ToLower(n[:i]) + n[i:])
				if i > 1 {
					e.name(strings.ToLower(n[:i-1]) + n[i-1:])
				}
			}
		}
	}
	if p.class {
		e.super(p.name)
		if p.sealed {
			for _, s := range p.supers {
				e.leaf(s)
			}
		}
	}
	if p.outer != "" {
		e.super(p.outer)
		if p.whole || p.companion {
			e.name(p.outer)
		}
	}
}

func (e *edit) any(names []string) bool {
	return slices.ContainsFunc(names, func(n string) bool { return e.names[n] })
}

func anyOf(set map[string]bool, w map[string]struct{}, text string) bool {
	for n := range set {
		if _, ok := w[n]; ok || !isWord(n) && strings.Contains(text, n) {
			return true
		}
	}
	return false
}

// affected returns which files to compile again when the texts last of the
// files at paths become srcs, and which of those files' omitted types it
// takes not to have changed: only the expressions they come from did.
// With follow, it takes them to have. java returns the texts of the
// module's Java sources. ok is false if it can't tell, or if
// it is every file.
func affected(paths, last, srcs []string, java func() ([]string, error), follow bool, jobs int) (dirty, soft []bool, ok bool) {
	dirty, soft = make([]bool, len(srcs)), make([]bool, len(srcs))
	e := &edit{names: map[string]bool{}, supers: map[string]bool{}, leaves: map[string]bool{}}
	outlines := make([]*outline, len(srcs))
	local := make([]map[string]bool, len(srcs)) // the names an edited file imports otherwise
	for i := range srcs {
		if srcs[i] == last[i] {
			continue
		}
		dirty[i] = true
		old, ok1 := outlineOf(paths[i], last[i])
		cur, ok2 := outlineOf(paths[i], srcs[i])
		if !ok1 || !ok2 || old.header != cur.header {
			return nil, nil, false
		}
		outlines[i] = cur
		local[i] = map[string]bool{}
		for _, two := range [][2]*outline{{old, cur}, {cur, old}} {
			for n := range two[0].imports {
				if !two[1].imports[n] {
					n, _, _ = strings.Cut(n, " ")
					local[i][n] = true
				}
			}
			for k, p := range two[0].pieces {
				q := two[1].pieces[k]
				switch {
				case q != nil && q.hash == p.hash && q.class == p.class && q.fun == p.fun:
				case q != nil && q.soft == p.soft && q.class == p.class && q.fun == p.fun && !follow:
					soft[i] = true
				default:
					e.change(p)
					if p.class {
						for _, s := range p.supers {
							e.leaf(s)
						}
					}
				}
			}
		}
	}
	var in []map[string]struct{}
	for e.grown = true; e.grown; {
		e.grown = false
		if e.everywhere {
			return nil, nil, false
		}
		if len(e.names) == 0 && !slices.ContainsFunc(local, func(m map[string]bool) bool { return len(m) > 0 }) {
			break
		}
		if in == nil {
			in = make([]map[string]struct{}, len(srcs))
			parallel(len(srcs), jobs, func(i int) { in[i] = words(srcs[i]) })
		}
		for i := range srcs {
			writes := anyOf(e.names, in[i], srcs[i])
			if !writes && !anyOf(e.supers, in[i], srcs[i]) && !anyOf(e.leaves, in[i], srcs[i]) && len(local[i]) == 0 {
				continue
			}
			o := outlines[i]
			if o == nil {
				var ok bool
				if o, ok = outlineOf(paths[i], srcs[i]); !ok {
					return nil, nil, false
				}
				outlines[i] = o
			}
			inherits := func(supers []string) bool {
				return slices.ContainsFunc(supers, func(n string) bool { return e.supers[n] })
			}
			dirty[i] = dirty[i] || writes || inherits(o.supers)
			for _, a := range o.aliases {
				if e.names[a.of] {
					e.name(a.name)
				}
				if e.supers[a.of] {
					e.super(a.name)
				}
				if e.leaves[a.name] {
					e.leaf(a.of)
				}
			}
			for _, c := range o.local {
				if inherits(c.supers) {
					e.super(c.name)
				}
			}
			for _, p := range o.pieces {
				if e.any(p.refs) || len(local[i]) > 0 && len(p.refs) > 0 && (local[i]["*"] || slices.ContainsFunc(p.refs, func(n string) bool { return local[i][n] })) {
					e.change(p)
				} else if p.class && inherits(p.supers) {
					e.super(p.name)
				}
				if e.leaves[p.name] && p.sealed {
					e.change(p)
				} else if e.leaves[p.name] && p.alias {
					for _, n := range p.refs {
						e.leaf(n)
					}
				}
			}
		}
	}
	if len(e.names)+len(e.supers) > 0 {
		java, err := java()
		if err != nil {
			return nil, nil, false
		}
		all := map[string]bool{}
		for _, set := range []map[string]bool{e.names, e.supers} {
			for n := range set {
				all[n] = true
				if r, size := utf8.DecodeRuneInString(n); size > 0 {
					upper := string(unicode.ToUpper(r)) + n[size:]
					all["get"+upper], all["set"+upper] = true, true
				}
			}
		}
		for _, src := range java {
			if anyOf(all, words(src), src) {
				return nil, nil, false // Kotlin code may see the change through it
			}
		}
	}
	return dirty, soft, slices.Contains(dirty, false)
}

// declaredTypes returns the types of the functions and properties of a
// checked file, in order: equal for two texts of a file that differ only
// in the expressions that omitted types come from if the types are the
// same. It isn't equal to itself if one is of a class without a name,
// which is another class in each compile.
func declaredTypes(f *syntax.File) (ts []string, ok bool) {
	ok = true
	var walk func(ds []syntax.Decl)
	walk = func(ds []syntax.Decl) {
		for _, d := range ds {
			switch d := d.(type) {
			case *syntax.FunDecl:
				if !d.Generated && d.Sym != nil {
					ts = append(ts, typeKey(d.Sym.Ret, &ok, 0))
				}
			case *syntax.PropDecl:
				if !d.Generated && d.Sym != nil {
					ts = append(ts, typeKey(d.Sym.Type, &ok, 0))
				}
			case *syntax.ClassDecl:
				walk(d.Members)
			}
		}
	}
	walk(f.Decls)
	return ts, ok
}

// typeKey returns what tells t from other types.
func typeKey(t types.Type, ok *bool, depth int) string {
	var b strings.Builder
	b.WriteString(strconv.Itoa(int(t.K)))
	for i, set := range []bool{t.N, t.P, t.D, t.E, t.B, t.F, t.Q} {
		if set {
			b.WriteByte("NPDEBFQ"[i])
		}
	}
	if t.X > 0 || t.M > 0 {
		b.WriteString("X" + strconv.Itoa(int(t.X)) + strings.Join(t.Markers(), ","))
	}
	switch {
	case depth > 20:
		*ok = false
	case t.IsParam():
		p := t.Param()
		b.WriteString("'" + p.Name)
		if p.Intersection || p.Union {
			for _, bound := range p.Bounds {
				b.WriteString("&" + typeKey(bound, ok, depth+1))
			}
		}
	default:
		if t.C != nil {
			if t.C.Local || t.C.Anonymous {
				*ok = false
			}
			b.WriteString(":" + t.C.Name)
		}
		if t.A != nil {
			b.WriteByte('<')
			for _, a := range t.A.List {
				b.WriteString(strconv.Itoa(int(a.V)) + typeKey(a.T, ok, depth+1) + ",")
			}
			b.WriteByte('>')
		}
	}
	return b.String()
}
