package lower

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/barteo/kotlin-compiler-go/internal/syntax"
	"github.com/barteo/kotlin-compiler-go/internal/types"
	"github.com/barteo/kotlin-compiler-go/psi"
)

// TestDifferential checks that lowering the psi tree of every test file
// kc parses gives the AST kc's parser gives.
func TestDifferential(t *testing.T) {
	var files []string
	err := filepath.WalkDir("../../testdata", func(path string, d os.DirEntry, err error) error {
		if err == nil && !d.IsDir() && strings.HasSuffix(path, ".kt") {
			files = append(files, path)
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(files) == 0 {
		t.Fatal("no test files")
	}
	for _, path := range files {
		t.Run(strings.TrimPrefix(path, "../../testdata/"), func(t *testing.T) {
			b, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			src := string(b)
			want, errs := syntax.ParseAll(path, src)
			if len(errs) > 0 {
				t.Skipf("kc rejects the file: %v", errs[0])
			}
			snap := psi.Parse(path, src)
			if ds := snap.Diagnostics(); len(ds) > 0 {
				t.Skipf("psi diagnostics: %v", ds[0])
			}
			got, _, lerrs := File(snap)
			if len(lerrs) > 0 {
				t.Fatalf("lowering failed: %v", lerrs[0])
			}
			if d := syntax.Diff(want, got, !isASCII(src)); d != "" {
				t.Errorf("ASTs differ:\n%s", d)
			}
		})
	}
}

func isASCII(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] >= 0x80 {
			return false
		}
	}
	return true
}

// TestNamelessObject checks that an object declaration without its name
// is kept, named as FIR names it, with the error reported in the file.
func TestNamelessObject(t *testing.T) {
	src := "class Outer {\n    @Anno\n    object : Any {\n    }\n    fun f() {}\n}\n"
	f, _, errs := File(psi.Parse("A.kt", src))
	if len(errs) > 0 {
		t.Fatalf("lowering failed: %v", errs[0])
	}
	if len(f.Errors) != 1 || f.Errors[0].Msg != "Name expected" || f.Errors[0].Pos.String() != "3:11" {
		t.Errorf("got errors %v, want Name expected at 3:11", f.Errors)
	}
	var names []string
	for _, m := range f.Decls[0].(*syntax.ClassDecl).Members {
		switch m := m.(type) {
		case *syntax.ClassDecl:
			names = append(names, m.Name)
		case *syntax.FunDecl:
			names = append(names, m.Name)
		}
	}
	if got, want := strings.Join(names, " "), NoNameProvided+" f"; got != want {
		t.Errorf("got members %q, want %q", got, want)
	}
}

// TestUnclosedPropertyType checks that a property whose type's argument
// list isn't closed is kept with the type as far as it parsed, as FIR
// keeps it, with the error reported in the file.
func TestUnclosedPropertyType(t *testing.T) {
	src := "class Foo<P> {\n    val a: Bar<out P!!> = TODO()\n    val b: Int = 1\n}\n"
	f, _, errs := File(psi.Parse("A.kt", src))
	if len(errs) > 0 {
		t.Fatalf("lowering failed: %v", errs[0])
	}
	if len(f.Errors) != 1 || f.Errors[0].Msg != "Expecting a '>'" {
		t.Errorf("got errors %v, want Expecting a '>'", f.Errors)
	}
	var got []string
	for _, m := range f.Decls[0].(*syntax.ClassDecl).Members {
		if p, ok := m.(*syntax.PropDecl); ok {
			got = append(got, fmt.Sprintf("%s %s %v", p.Name, p.Type.Name, len(p.Type.Args)))
		}
	}
	if got, want := strings.Join(got, ", "), "a Bar 1, b Int 0"; got != want {
		t.Errorf("got properties %q, want %q", got, want)
	}
}

// TestUnclosedPropertyContext checks that a top-level property whose
// context parameter list is a val's, context(val a: String), which
// kotlinc's grammar doesn't close, is kept as the property it declares,
// as K2 keeps it: two such are a redeclaration
// (contextParameters/declarationAndUsages/valVarOnContextParameter.kt).
func TestUnclosedPropertyContext(t *testing.T) {
	src := "context(val a: String)\nval b: Int get() = 1\n"
	f, _, errs := FileRecovering(psi.Parse("A.kt", src))
	if len(errs) > 0 {
		t.Fatalf("lowering failed: %v", errs[0])
	}
	var got []string
	for _, d := range f.Decls {
		if p, ok := d.(*syntax.PropDecl); ok {
			got = append(got, p.Name)
		}
	}
	if got, want := strings.Join(got, ", "), "a, b"; got != want {
		t.Errorf("got properties %q, want %q", got, want)
	}
}

// TestOutOfRangeFloats checks that a floating-point literal out of range
// is infinity or zero, as kc's parser and kotlinc read it, not an error.
func TestOutOfRangeFloats(t *testing.T) {
	src := "val a = 1e400\nval b = 1e-400\nval c = 1e40f\nval d = 1_0.5F\n"
	want, errs := syntax.ParseAll("A.kt", src)
	if len(errs) > 0 {
		t.Fatalf("kc's parser rejects the file: %v", errs[0])
	}
	got, _, lerrs := File(psi.Parse("A.kt", src))
	if len(lerrs) > 0 {
		t.Fatalf("lowering failed: %v", lerrs[0])
	}
	if d := syntax.Diff(want, got, false); d != "" {
		t.Errorf("ASTs differ:\n%s", d)
	}
}

// TestRedundantPrefixes checks the string literals with a redundant
// interpolation prefix that recovery reads from the tree of a file with
// syntax errors: those of statements it leaves out too, but not those
// inside a syntax error or under an annotation that may suppress the
// warning.
func TestRedundantPrefixes(t *testing.T) {
	src := "fun f() {\n" +
		"    $\"${}\"\n" + // 2: an error in a template entry
		"    $\"a\"\n" + // 3
		"    $$\"${}\"\n" + // 4: text that looks like an entry
		"    $$\"a\"\n" + // 5
		"    $$\"$${}\"\n" + // 6: an entry, with an error
		"    $$\"\\$a\"\n" + // 7: an escaped $ looks like one too
		"    \"a\"\n" +
		"    @Suppress(\"REDUNDANT_INTERPOLATION_PREFIX\") $\"a\"\n" +
		"    @Suppress(\"UNUSED_VARIABLE\") $\"a\"\n" + // 10
		"}\n" +
		"@Suppress(\"warnings\") fun g() { $\"a\" }\n" +
		"val x = $\"a\" +\n" // 13: left out with its declaration
	f, _, errs := FileRecovering(psi.Parse("a.kt", src))
	if len(errs) == 0 {
		t.Fatal("no syntax errors")
	}
	var got []int
	for _, p := range f.RedundantPrefixes {
		got = append(got, p.Line)
	}
	if want := []int{2, 3, 5, 10, 13}; !slices.Equal(got, want) {
		t.Errorf("lines of redundant prefixes: got %v, want %v", got, want)
	}
	if f, _, errs := File(psi.Parse("a.kt", "val x = $\"a\"\n")); len(errs) > 0 || f.RedundantPrefixes != nil {
		t.Errorf("a file without syntax errors: errors %v, prefixes %v", errs, f.RedundantPrefixes)
	}
}

// TestAliasWithoutType checks that recovery keeps a typealias written
// without '=' and its type, as FIR does, of an error type, and with it
// the class it is a member of.
func TestAliasWithoutType(t *testing.T) {
	src := "interface I {\n    typealias A\n}\ntypealias B<T>\n"
	s := psi.Parse("a.kt", src)
	if len(s.Diagnostics()) == 0 {
		t.Fatal("no syntax errors")
	}
	f, _, errs := FileRecovering(s)
	if len(errs) > 0 {
		t.Errorf("declarations left out: %v", errs)
	}
	var aliases []string
	var walk func(ds []syntax.Decl)
	walk = func(ds []syntax.Decl) {
		for _, d := range ds {
			switch d := d.(type) {
			case *syntax.ClassDecl:
				walk(d.Members)
			case *syntax.TypeAliasDecl:
				aliases = append(aliases, d.Name)
				if d.Type == nil || d.Type.Known == nil || d.Type.Known.K != types.Invalid {
					t.Errorf("typealias %s: type %v, want an error type", d.Name, d.Type)
				}
			}
		}
	}
	walk(f.Decls)
	if want := []string{"A", "B"}; !slices.Equal(aliases, want) {
		t.Errorf("typealiases %v, want %v", aliases, want)
	}
}

// TestSignatures checks which block bodies Signatures lowers empty: not
// an inline function's or accessor's, one that starts with a contract,
// or an expression body.
func TestSignatures(t *testing.T) {
	src := `class A {
    init { println(1) }
    constructor(x: Int) { println(x) }
    val p: Int get() { return 1 }
    val q: Int inline get() { return 2 }
    fun f(): Int { return 3 }
    inline fun g(): Int { return 4 }
    fun h() = 5
}
fun c(x: Any?): Boolean {
    contract { returns(true) implies (x != null) }
    return x != null
}
fun broken() { val y = (1 + ; }
`
	f, _, errs := Signatures(psi.Parse("A.kt", src))
	if len(errs) > 0 {
		t.Fatalf("lowering failed: %v", errs[0])
	}
	stmts := func(b *syntax.Block) int {
		if b == nil {
			return -1
		}
		return len(b.Stmts)
	}
	var got []string
	for _, d := range f.Decls {
		switch d := d.(type) {
		case *syntax.ClassDecl:
			for _, m := range d.Members {
				switch m := m.(type) {
				case *syntax.InitBlock:
					got = append(got, fmt.Sprintf("init %d", stmts(m.Body)))
				case *syntax.SecondaryCtor:
					got = append(got, fmt.Sprintf("constructor %d", stmts(m.Body)))
				case *syntax.PropDecl:
					got = append(got, fmt.Sprintf("%s %d", m.Name, stmts(m.Getter.Body)))
				case *syntax.FunDecl:
					got = append(got, fmt.Sprintf("%s %d %v", m.Name, stmts(m.Body), m.ExprBody != nil))
				}
			}
		case *syntax.FunDecl:
			got = append(got, fmt.Sprintf("%s %d", d.Name, stmts(d.Body)))
		}
	}
	want := "init 0, constructor 0, p 0, q 1, f 0 false, g 1 false, h -1 true, c 2, broken 0"
	if got := strings.Join(got, ", "); got != want {
		t.Errorf("got %q, want %q", got, want)
	}
}

// TestLost checks what FileRecovering records of what it leaves out of a
// file: declarations, or the bodies of the outermost declarations that
// lost only statements nothing else sees, by their lines.
func TestLost(t *testing.T) {
	for _, tc := range []struct {
		name, src string
		decls     bool
		bodies    string // the lines of each span, "from-to", space separated
	}{
		{"statement", "fun f() {\n    val x = if\n}\n", false, "1-3"},
		{"member", "class C {\n    fun g() {\n        if\n    }\n}\n", false, "2-4"},
		{"local fun", "fun f() {\n    fun g() {\n        if\n    }\n}\n", false, "1-5"},
		{"init block", "class C {\n    val a = 1\n    init {\n        if\n    }\n}\n", false, "1-6"},
		{"accessor", "val p: Int\n    get() {\n        val x = if\n    }\n", false, "1-4"},
		{"inline", "inline fun f() {\n    if\n}\n", true, ""},
		{"contract", "fun f() {\n    contract { }\n    if\n}\n", true, ""},
		{"expression body", "fun f() = run {\n    if\n}\n", true, ""},
		{"initializer", "val p by lazy {\n    if\n}\n", true, ""},
		// A parameter list without ')' keeps its function, as in K2.
		{"declaration", "fun f( {\n}\nfun g() {}\n", false, ""},
		{"import", "import a.\nfun f() {}\n", true, ""},
		{"stray brace", "fun f() {}\n}\n", false, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, _, errs := FileRecovering(psi.Parse("A.kt", tc.src))
			if len(errs) == 0 && f.Lost != nil {
				t.Errorf("lost %+v without an error", *f.Lost)
			}
			var lost syntax.Lost
			if f.Lost != nil {
				lost = *f.Lost
			}
			var bodies []string
			for _, s := range lost.Bodies {
				bodies = append(bodies, fmt.Sprintf("%d-%d", s.From.Line, s.To.Line))
			}
			if lost.Decls != tc.decls || strings.Join(bodies, " ") != tc.bodies {
				t.Errorf("got Decls %v, bodies %q (errors %v); want %v, %q", lost.Decls, strings.Join(bodies, " "), errs, tc.decls, tc.bodies)
			}
		})
	}
}

// TestRecoveredParts checks the code FileRecovering keeps of
// declarations with syntax errors, whose types, annotations and
// initializers kotlinc still resolves.
func TestRecoveredParts(t *testing.T) {
	param := func(f *syntax.File) *syntax.TypeRef {
		return f.Decls[0].(*syntax.FunDecl).Params[0].Type
	}
	for _, tc := range []struct {
		name, src string
		ok        func(f *syntax.File) bool
	}{
		{"dangling context", "context(a: A)\n", func(f *syntax.File) bool {
			return len(f.DanglingContexts) == 1 && f.DanglingContexts[0].Type.Name == "A"
		}},
		{"member dangling context", "class C {\n    context(a: A)\n}\n", func(f *syntax.File) bool {
			return len(f.Decls[0].(*syntax.ClassDecl).DanglingContexts) == 1
		}},
		{"top-level destructuring", "val (a, b) = 1 to 2\n", func(f *syntax.File) bool {
			fd, ok := f.Decls[0].(*syntax.FunDecl)
			return ok && fd.Generated && fd.Visibility == syntax.Private && fd.ExprBody != nil
		}},
		{"member destructuring", "class C {\n    val (a, b) = 1 to 2\n}\n", func(f *syntax.File) bool {
			fd, ok := f.Decls[0].(*syntax.ClassDecl).Members[0].(*syntax.FunDecl)
			return ok && fd.Generated && fd.ExprBody != nil
		}},
		{"qualified type without its name", "fun foo(a: A.) {}\n", func(f *syntax.File) bool {
			return param(f).Name == "A"
		}},
		{"annotated type without a type", "fun foo(a: List<@Anno(X)>) {}\n", func(f *syntax.File) bool {
			arg := param(f).Args[0].Type
			return arg.Known != nil && len(arg.Annotations) == 1
		}},
		{"annotation of nothing", "fun foo() {\n    @Anno\n}\n", func(f *syntax.File) bool {
			x := f.Decls[0].(*syntax.FunDecl).Body.Stmts[0].(*syntax.ExprStmt).X
			return syntax.IsInvalid(x) && len(f.Annotated[x]) == 1
		}},
		{"nameless callable reference", "fun foo() {\n    f(::)\n}\n", func(f *syntax.File) bool {
			c := f.Decls[0].(*syntax.FunDecl).Body.Stmts[0].(*syntax.ExprStmt).X.(*syntax.Call)
			return syntax.IsInvalid(c.Args[0])
		}},
		{"selector missing in a template", "fun foo() = \"${buf.}\"\n", func(f *syntax.File) bool {
			return f.Decls[0].(*syntax.FunDecl).ExprBody != nil
		}},
		{"companion block's dangling annotation", "class C {\n    companion {\n        fun t() {}\n        @Anno\n    }\n}\n", func(f *syntax.File) bool {
			blk, ok := f.Decls[0].(*syntax.ClassDecl).Members[0].(*syntax.CompanionBlock)
			return ok && len(blk.Members) == 1 && len(blk.Dangling) == 1
		}},
		{"nameless function with modifiers", "class C {\n    @Anno companion {\n        fun t() {}\n    }\n}\n", func(f *syntax.File) bool {
			fd, ok := f.Decls[0].(*syntax.ClassDecl).Members[0].(*syntax.FunDecl)
			return ok && fd.Name == NoNameProvided && fd.Body != nil && len(fd.Annotations) == 1 && len(f.Errors) == 1
		}},
		{"names after a backing field", "val x: List<String>\n    field: MutableList<String> by lazy\n", func(f *syntax.File) bool {
			pd, ok := f.Decls[0].(*syntax.PropDecl)
			return ok && pd.BackingField != nil && pd.BackingField.Type.Name == "MutableList" && pd.BackingField.Init == nil
		}},
		{"nameless constructor parameters", "data class A(val x: Int, val, val : Int)\n", func(f *syntax.File) bool {
			ps := f.Decls[0].(*syntax.ClassDecl).CtorParams
			return len(ps) == 3 && ps[1].Name == NoNameProvided && ps[2].Name == NoNameProvided && ps[2].Type.Name == "Int"
		}},
		{"missing initializer", "abstract class C {\n    abstract var x: String = ?\n    abstract fun f(): String =\n}\n", func(f *syntax.File) bool {
			ms := f.Decls[0].(*syntax.ClassDecl).Members
			if len(ms) != 2 {
				return false
			}
			pd, ok1 := ms[0].(*syntax.PropDecl)
			fd, ok2 := ms[1].(*syntax.FunDecl)
			return ok1 && ok2 && pd.Init == nil && fd.ExprBody == nil && fd.Body == nil
		}},
		{"local destructuring with a broken entry", "fun foo(p: P) {\n    val ( = p)\n}\n", func(f *syntax.File) bool {
			d, ok := f.Decls[0].(*syntax.FunDecl).Body.Stmts[0].(*syntax.Destructure)
			return ok && len(d.Names) == 0
		}},
		{"dotted type alias name", "typealias java.util.Date = String\n", func(f *syntax.File) bool {
			_, ok := f.Decls[0].(*syntax.TypeAliasDecl)
			return ok
		}},
		{"if without a body", "fun foo(c: Boolean) {\n    if (c)\n}\n", func(f *syntax.File) bool {
			s := f.Decls[0].(*syntax.FunDecl).Body.Stmts
			if len(s) != 1 {
				return false
			}
			x, ok := s[0].(*syntax.ExprStmt).X.(*syntax.If)
			return ok && len(x.Then.Stmts) == 1 && syntax.IsInvalid(x.Then.Stmts[0].(*syntax.ExprStmt).X)
		}},
		{"argument without its comma", "fun foo() {\n    f(1 2)\n}\n", func(f *syntax.File) bool {
			c, ok := f.Decls[0].(*syntax.FunDecl).Body.Stmts[0].(*syntax.ExprStmt).X.(*syntax.Call)
			return ok && len(c.Args) == 2
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, _, errs := FileRecovering(psi.Parse("A.kt", tc.src))
			if f.Lost != nil && f.Lost.Decls {
				t.Fatalf("lost declarations (errors %v)", errs)
			}
			if !tc.ok(f) {
				t.Errorf("not kept (errors %v)", errs)
			}
		})
	}
}

// TestTypeArgsWithoutCall checks that File lowers type arguments without
// a call, which kotlinc compiles: a name's, before a safe call too, as a
// property access (File.PropTypeArgs), and a qualifier's before a dot
// (File.QualifierTypeArgs).
func TestTypeArgsWithoutCall(t *testing.T) {
	src := "fun f() {\n    Unit<Int>\n    Unit<Int>?.toString()\n    a.b<Int>.c\n    C<Int>.Companion\n    g(Unit<Int>)\n}\n"
	f, _, errs := File(psi.Parse("A.kt", src))
	if len(errs) > 0 {
		t.Fatalf("lowering failed: %v", errs[0])
	}
	var props, quals []string
	for _, p := range f.PropTypeArgs {
		props = append(props, p.String())
	}
	for _, p := range f.QualifierTypeArgs {
		quals = append(quals, p.String())
	}
	slices.Sort(props)
	if want := []string{"2:9", "3:9", "4:8", "6:11"}; !slices.Equal(props, want) {
		t.Errorf("PropTypeArgs at %v, want %v", props, want)
	}
	if want := []string{"5:6"}; !slices.Equal(quals, want) {
		t.Errorf("QualifierTypeArgs at %v, want %v", quals, want)
	}
}

// TestMissingDelegationCallee checks that FileRecovering keeps a secondary
// constructor whose delegation call has no this or super, as FIR, which
// calls the superclass's constructor with the arguments.
func TestMissingDelegationCallee(t *testing.T) {
	src := "open class Base\nclass C : Base {\n    constructor(a: String) : (1) {}\n}\n"
	f, _, errs := FileRecovering(psi.Parse("A.kt", src))
	if len(errs) != 1 {
		t.Fatalf("errors %v, want the syntax error", errs)
	}
	cd := f.Decls[1].(*syntax.ClassDecl)
	scs := cd.Secondaries()
	if cd.HasPrimary || len(scs) != 1 {
		t.Fatalf("primary %v, secondary constructors %d", cd.HasPrimary, len(scs))
	}
	d := scs[0].Delegation
	if d == nil || scs[0].ToThis || len(d.Args) != 1 {
		t.Fatalf("delegation %+v", d)
	}
	if id, ok := d.Fun.(*syntax.Ident); !ok || id.Name != "super" {
		t.Errorf("delegation callee %v, want super", d.Fun)
	}
}

// TestEmptySuperType checks that super<>.foo(), a syntax error, is kept
// with a super whose type recovery couldn't read, whose member the
// checker reports unresolved as kotlinc does (thisAndSuper/Super.kt).
func TestEmptySuperType(t *testing.T) {
	src := "interface T { fun foo() {} }\nclass A : T {\n    fun t() {\n        super<>.foo()\n    }\n}\n"
	f, _, errs := FileRecovering(psi.Parse("A.kt", src))
	if len(errs) == 0 {
		t.Fatal("no syntax error")
	}
	if f.Lost != nil && len(f.Lost.Dropped) > 0 {
		t.Fatalf("dropped %v, want the call kept", f.Lost.Dropped)
	}
	fd := f.Decls[1].(*syntax.ClassDecl).Members[0].(*syntax.FunDecl)
	es, ok := fd.Body.Stmts[0].(*syntax.ExprStmt)
	if !ok {
		t.Fatalf("statement %T", fd.Body.Stmts[0])
	}
	call, ok := es.X.(*syntax.Call)
	if !ok {
		t.Fatalf("expression %T, want a call", es.X)
	}
	m, ok := call.Fun.(*syntax.Member)
	if !ok {
		t.Fatalf("callee %T", call.Fun)
	}
	if s, ok := m.X.(*syntax.Super); !ok || !s.BadIface || s.Iface != nil {
		t.Errorf("receiver %+v, want a super with BadIface", m.X)
	}
}

// TestAnonymousFunctionTypeParams checks that an anonymous function's type
// parameters, an error, are kept by name, which the checker keeps in scope
// of its body as kotlinc does.
func TestAnonymousFunctionTypeParams(t *testing.T) {
	src := "fun test() {\n    val anon = fun <T, U> (x: Any) {}\n}\n"
	f, _, _ := FileRecovering(psi.Parse("A.kt", src))
	stmt := f.Decls[0].(*syntax.FunDecl).Body.Stmts[0]
	var lam *syntax.Lambda
	syntax.Inspect(stmt, func(n any) bool {
		if l, ok := n.(*syntax.Lambda); ok && l.Anon {
			lam = l
		}
		return lam == nil
	})
	if lam == nil {
		t.Fatal("no anonymous function")
	}
	if got := strings.Join(lam.AnonTParams, ","); got != "T,U" {
		t.Errorf("type parameters %q, want T,U", got)
	}
}
