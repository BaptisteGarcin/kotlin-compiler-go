package codegen

import (
	"maps"
	"slices"
	"strings"

	cf "github.com/barteo/kotlin-compiler-go/internal/classfile"
	"github.com/barteo/kotlin-compiler-go/internal/types"
)

// Kotlin's collection types on the JVM.
//
// A class of the program that implements Kotlin's read-only collection
// types, List or Map.Entry, implements their Java interfaces on the JVM,
// java.util.List or Map$Entry, which kotlinc completes as Java expects:
//
//   - KMappedMarker marks it, among its interfaces, if it implements one of
//     the types directly.
//   - Members that Kotlin names differently from Java, such as the
//     property size and the method size(), get final bridges to the
//     Kotlin ones.
//   - Members that Java declares with an Object parameter, such as
//     contains(Object), get final bridges that return what kotlinc's do
//     (false, -1 or null) for an argument of another type than the one
//     the class gives the parameter. If the class doesn't override one, it
//     gets a method with that type that calls its superclass's. Where the
//     class gives a parameter or the result a value class, that member has
//     a mangled name and takes the underlying value, as the class's own
//     functions do.
//   - Each member of the mutable type that the class doesn't implement,
//     add(E) or Java's mutating default methods such as sort(Comparator),
//     is a stub that throws an UnsupportedOperationException.
//   - A Collection gets toArray() and toArray(T[]), which convert it with
//     the standard library's CollectionToArray.
//
// None of this is written where a superclass, such as the standard
// library's AbstractList, already has the method.

// readOnlyMsg is the message of the UnsupportedOperationException that the
// stubs of a read-only collection throw.
const readOnlyMsg = "Operation is not supported for read-only collection"

// renamedProps are the properties of Kotlin's collection types whose Java
// methods have other names.
var renamedProps = map[string]bool{"size": true, "keys": true, "values": true, "entries": true}

// renamedOrder is the order in which kotlinc writes their methods.
var renamedOrder = []string{"values", "size", "keys", "entries"}

// typeSafe are the members of Kotlin's collection types that Java declares
// with Object parameters, by Kotlin type: the indices of those parameters,
// and what the bridge returns for an argument of another type. They are
// in the order Kotlin declares them, which kotlinc writes the bridges in.
var typeSafe = map[string][]namedSafeBridge{
	"kotlin/collections/Collection": {{"contains", safeBridge{[]int{0}, falseResult}}},
	"kotlin/collections/List": {
		{"indexOf", safeBridge{[]int{0}, minusOne}}, {"lastIndexOf", safeBridge{[]int{0}, minusOne}},
	},
	"kotlin/collections/Map": {
		{"containsKey", safeBridge{[]int{0}, falseResult}}, {"containsValue", safeBridge{[]int{0}, falseResult}},
		{"get", safeBridge{[]int{0}, nullResult}}, {"getOrDefault", safeBridge{[]int{0}, defaultArg}},
	},
	"kotlin/collections/MutableCollection": {{"remove", safeBridge{[]int{0}, falseResult}}},
	"kotlin/collections/MutableMap":        {{"remove", safeBridge{[]int{0}, nullResult}}, {"remove", safeBridge{[]int{0, 1}, falseResult}}},
}

// namedSafeBridge is a type-safe bridge of a member by its name.
type namedSafeBridge struct {
	name string
	safeBridge
}

// safeBridge describes a type-safe bridge: the parameters it checks and
// its result for an argument of another type.
type safeBridge struct {
	params []int
	result int
}

// The results of type-safe bridges for arguments of other types.
const (
	falseResult = iota
	minusOne
	nullResult
	defaultArg // the last argument: getOrDefault's default value
)

// The kinds of collMethod.
const (
	collRenamed     = iota // a final bridge to the Kotlin member: size() to getSize()
	collAbstract           // the Kotlin member of an abstract class, which Java names otherwise
	collSpecialized        // a member with the class's parameter type, which calls the superclass's
	collSafeBridge         // a final type-safe bridge
	collStub               // throws an UnsupportedOperationException
	collToArray            // toArray() or toArray(T[])
	collBridge             // a bridge to the Kotlin member: remove(int) to removeAt(int)
	collGuard              // not a method: the class's override, which returns a result for null
)

// collMethod is a method that a class gets for its collection types.
type collMethod struct {
	kind       int
	name, desc string
	// target is the name and descriptor of the method a bridge calls: the
	// Kotlin member, or the superclass's for collSpecialized.
	target string
	safe   safeBridge
	// erased is set on a type-safe bridge all of whose parameters have
	// Java's types.
	erased bool
	// nullable is set on a type-safe bridge's checked parameters that
	// take null.
	nullable []bool
	// synthetic is set, as kotlinc sets it, on the stub or bridge with
	// Java's erased descriptor of a member that the class also has with
	// its own types: add(Object) beside add(String).
	synthetic bool
	// fun is a stub's member of the mutable type. params and ret are the
	// types of a member's parameters and result as the class sees them:
	// a stub's generic signature's, and where a bridge or its target has
	// a value class's value unboxed, what to box it as.
	fun    *types.FunSym
	params []*types.VarSym
	ret    types.Type
}

// collMember is the class that viewName's functions are members of.
var collMember = &types.ClassSym{}

// viewName returns the JVM name of a collection type's member name as a
// class sees it, with these parameters and result: mangled if one is of a
// value class, as kotlinc's.
func viewName(name string, params []*types.VarSym, ret types.Type) string {
	return (&types.FunSym{Name: name, Owner: collMember, Params: params, Ret: ret}).JVM()
}

// viewParams returns f's parameters as a class sees them whose supertype
// has the type arguments s.
func viewParams(s types.Subst, f *types.FunSym) []*types.VarSym {
	params := make([]*types.VarSym, len(f.Params))
	for i, p := range f.Params {
		q := *p
		q.Type = s.ApplyIn(p.Type)
		if p.Type.IsParam() && q.Type.P && types.IsValue(types.HeldAs(q.Type)) && !p.Type.N {
			q.Type = q.Type.NonNull() // a Java class's K!, for its Map<K!, V!>
		}
		params[i] = &q
	}
	return params
}

func (m collMethod) final() bool { return m.kind == collRenamed || m.kind == collSafeBridge }

// param returns the type of m's parameter i as the class sees it.
func (m collMethod) param(i int) types.Type {
	if i >= len(m.params) {
		return types.InvalidType
	}
	return m.params[i].Type
}

// argSubst maps the type parameters of t's class to t's arguments.
func argSubst(t types.Type) types.Subst {
	s := types.Subst{}
	if t.C == nil {
		return s
	}
	for i, p := range t.C.TypeParams {
		if i < t.A.Len() {
			s[p] = t.A.Get(i)
		}
	}
	return s
}

// mappedSupers returns the Kotlin collection types among cls's supertypes,
// as cls sees them, nearest first.
func mappedSupers(cls *types.ClassSym) []types.Type {
	var out []types.Type
	seen := map[*types.ClassSym]bool{cls: true}
	queue := []types.Type{cls.This()}
	for len(queue) > 0 {
		t := queue[0]
		queue = queue[1:]
		c := t.C
		c.Ensure()
		s := argSubst(t)
		for _, st := range c.Supers {
			st = s.Apply(st)
			if st.K != types.Class || st.C == nil || seen[st.C] {
				continue
			}
			seen[st.C] = true
			st.C.Ensure()
			if st.C.Java != nil {
				out = append(out, st)
			}
			queue = append(queue, st)
		}
	}
	return out
}

// directlyMapped reports whether one of cls's own supertypes is a Kotlin
// collection type, which KMappedMarker then marks.
func directlyMapped(cls *types.ClassSym) bool {
	for _, st := range cls.Supers {
		if st.C != nil && st.C.Java != nil && st.C.ReadOnly == nil {
			return true
		}
	}
	return false
}

// jvmMethods returns the methods of a class with code, by name and
// descriptor, and whether each is final: those of the program are
// computed from its symbols, since its own class file may not be
// generated yet. It memoizes the result in the compilation's cache.
func (cc *Cache) jvmMethods(cls *types.ClassSym) map[string]bool {
	if cls == nil {
		return nil
	}
	if m, ok := cc.methods.Load(cls); ok {
		return m.(map[string]bool)
	}
	m := map[string]bool{}
	if cls.External {
		cls.Ensure()
		for nd, acc := range cls.JVMMethods {
			if acc&cf.AccAbstract == 0 {
				m[nd] = acc&cf.AccFinal != 0
			}
		}
	} else {
		for nd, final := range declaredMethods(cls, false) {
			m[nd] = final
		}
		for _, cm := range cc.collectionMethods(cls) {
			if cm.kind != collAbstract {
				m[cm.name+cm.desc] = cm.final()
			}
		}
	}
	cc.methods.Store(cls, m)
	return m
}

// superMethods returns the methods with code of cls's superclasses, and
// whether each is final.
func (cc *Cache) superMethods(cls *types.ClassSym) map[string]bool {
	out := map[string]bool{}
	for s := cls.Super; s != nil; s = s.Super {
		s.Ensure()
		for nd, final := range cc.jvmMethods(s) {
			if _, ok := out[nd]; !ok {
				out[nd] = final
			}
		}
	}
	return out
}

// interfaceMethods returns the methods with code of the program's
// interfaces that cls implements, as ReadOnlyArray's iterator() { ... }:
// a class needs no stub of those.
func interfaceMethods(cls *types.ClassSym) map[string]bool {
	out := map[string]bool{}
	seen := map[*types.ClassSym]bool{}
	var visit func(c *types.ClassSym)
	visit = func(c *types.ClassSym) {
		if c == nil || seen[c] || c.External {
			return
		}
		seen[c] = true
		if c.Interface {
			for nd := range declaredMethods(c, false) {
				out[nd] = true
			}
		}
		visit(c.Super)
		for _, st := range c.Supers {
			visit(st.C)
		}
	}
	visit(cls)
	return out
}

// declaredMethods returns the methods that a class of the program
// declares, by name and descriptor, and whether each is final: its
// functions and accessors, with the bridges of its overrides, and with
// abstract ones if abstract is set.
func declaredMethods(cls *types.ClassSym, abstract bool) map[string]bool {
	m := map[string]bool{}
	for _, fs := range cls.Methods {
		for _, f := range fs {
			if f.Owner != cls || f.Abstract && !abstract || f.Static {
				continue
			}
			m[types.InstanceJVM(f)+funDesc(f)] = f.Final
			for _, b := range f.Bridges {
				m[b] = false
			}
		}
	}
	for _, p := range cls.Props {
		if p.Owner != cls || p.Private || p.Const || p.JvmField || p.Abstract && !abstract {
			continue
		}
		d, ok := types.Desc(types.FieldType(p))
		if !ok {
			continue
		}
		getter := types.GetterJVM(p)
		if cls.Value && p.Getter != nil {
			getter = types.InstanceJVM(p.Getter) // the box's, not the static -impl
		}
		m[getter+"()"+desc(types.GetterType(p))] = p.Final
		if p.Mutable && !p.SetterPrivate {
			m[types.SetterJVM(p)+"("+d+")V"] = p.Final
		}
		for _, b := range p.Bridges {
			m[b] = false
		}
	}
	return m
}

// collectionMethods returns the methods that class cls of the program
// gets for its Kotlin collection types (see the top of this file).
func (cc *Cache) collectionMethods(cls *types.ClassSym) []collMethod {
	if cls.Interface || cls.External {
		return nil
	}
	supers := mappedSupers(cls)
	if len(supers) == 0 {
		return nil
	}
	inherited := cc.superMethods(cls)
	own := declaredMethods(cls, true)
	var out []collMethod
	has := func(nd string) bool {
		if _, ok := own[nd]; ok {
			return true
		}
		_, ok := inherited[nd]
		return ok
	}
	added := map[string]bool{}
	add := func(m collMethod) {
		if added[m.name+m.desc] {
			return
		}
		added[m.name+m.desc] = true
		out = append(out, m)
		own[m.name+m.desc] = m.final()
	}
	inSupers := map[*types.ClassSym]bool{}
	for _, st := range supers {
		inSupers[st.C] = true
	}
	// The collection types a superclass implements: it has their stubs
	// and toArray, as the standard library's AbstractList has List's.
	bySuper := map[*types.ClassSym]bool{}
	if cls.Super != nil {
		for _, st := range mappedSupers(cls.Super) {
			bySuper[st.C] = true
		}
	}

	// Members that Java names otherwise: size() for the property size.
	for _, st := range supers {
		s := argSubst(st)
		for _, name := range renamedOrder {
			kp := st.C.KProps[name]
			if kp == nil {
				continue
			}
			g := kp.Getter
			java := g.JVM() + funDesc(g)
			jd := java[strings.IndexByte(java, '('):]
			if p := cls.Prop(name); p != nil && p.Owner == cls && "()"+desc(types.GetterType(p)) != jd {
				// An override of another type, keys: ImmutableSet<K>: as
				// with kotlinc, a final method with its type, and a bridge
				// with Java's.
				od := "()" + desc(types.GetterType(p))
				add(collMethod{kind: collRenamed, name: g.JVM(), desc: od, target: types.GetterJVM(p) + od})
				if _, ok := own[java]; !ok && !hasInherited(inherited, java) {
					add(collMethod{kind: collBridge, name: g.JVM(), desc: jd, target: g.JVM() + od})
				}
				continue
			}
			d, ok := types.Desc(s.Apply(g.Ret))
			if !ok {
				continue
			}
			kotlin := types.GetterName(name) + "()" + d
			if final, ok := inherited[java]; ok && !final && !has(kotlin) && !added[java] {
				if _, ok := own[java]; !ok {
					// A Java superclass's, as ArrayList's size(): as with
					// kotlinc, the Kotlin member calls it, and Java's is
					// a final bridge to the Kotlin member.
					add(collMethod{kind: collSpecialized, name: types.GetterName(name), desc: "()" + d, target: java})
					add(collMethod{kind: collRenamed, name: g.JVM(), desc: jd, target: kotlin})
					continue
				}
			}
			// A Java superclass's method that isn't final, as AbstractMap's
			// size(), which the class's own property overrides: as with
			// kotlinc, a final bridge to its getter overrides it.
			final, inheritedJava := inherited[java]
			ownProp := inheritedJava && !final && has(kotlin) && cls.Prop(name) != nil && cls.Prop(name).Owner == cls
			if _, ok := own[java]; ok && !isBridge(cls, java) || added[java] || inheritedJava && !ownProp {
				continue
			}
			if !has(kotlin) {
				if !cls.Abstract {
					continue
				}
				add(collMethod{kind: collAbstract, name: types.GetterName(name), desc: "()" + d})
			}
			add(collMethod{kind: collRenamed, name: g.JVM(), desc: jd, target: kotlin})
		}
	}

	// MutableList's removeAt(int), which is Java's remove(int): a final
	// bridge with the class's result type, unboxed, and one with Java's.
	for _, st := range supers {
		if st.C.KotlinName != "kotlin/collections/MutableList" {
			continue
		}
		s := argSubst(st)
		for _, f := range st.C.Methods["removeAt"] {
			java := f.JVM() + funDesc(f)
			view := viewRet(s, f.Ret)
			kd, ok1 := safeDesc(f.Params, view)
			bd, ok2 := safeDesc(f.Params, s.Apply(f.Ret))
			if !ok1 || !ok2 {
				continue
			}
			name := viewName("removeAt", f.Params, view)
			kotlin := name + kd
			if final, ok := inherited[java]; ok && !final && !has(kotlin) {
				// ArrayList's remove(int), which removeAt calls.
				add(collMethod{kind: collSpecialized, name: name, desc: kd, target: java, params: f.Params, ret: view})
			}
			if !has(kotlin) {
				if !cls.Abstract {
					continue
				}
				add(collMethod{kind: collAbstract, name: name, desc: kd})
			}
			if final, ok := inherited[f.JVM()+bd]; !ok || !final {
				add(collMethod{kind: collRenamed, name: f.JVM(), desc: bd, target: kotlin})
			}
			if !hasInherited(inherited, java) && !added[java] {
				add(collMethod{kind: collBridge, name: f.JVM(), desc: funDesc(f), target: kotlin, ret: view})
			}
		}
	}

	// Type-safe bridges of the members Java declares with Object
	// parameters, where the class gives them other types.
	guarded := map[string]bool{}
	list := slices.ContainsFunc(supers, func(st types.Type) bool { return st.C.KotlinName == "kotlin/collections/MutableList" })
	for _, st := range supers {
		safe := typeSafe[st.C.KotlinName]
		if safe == nil {
			continue
		}
		s := argSubst(st)
		for _, nb := range safe {
			name, sb := nb.name, nb.safeBridge
			// Default methods of Java's Map: only a superclass
			// implements them.
			platform := name == "getOrDefault" || name == "remove" && len(sb.params) == 2
			if platform && !bySuper[st.C] {
				continue
			}
			for _, f := range st.C.Methods[name] {
				if f.Platform && !platform || f.Static || name == "remove" && len(f.Params) != len(sb.params) {
					continue
				}
				java := funDesc(f)
				params := viewParams(s, f)
				nullable := make([]bool, len(sb.params))
				for _, q := range params {
					if name == "remove" && q.Type == types.IntType {
						// remove(Integer), not remove(int), which is
						// removeAt's on the JVM, as with kotlinc also for a
						// set. The other primitives' stay: remove(long).
						q.Type = q.Type.Nullable()
					}
					if name == "remove" && list && types.HeldAs(q.Type) == types.IntType && hasInherited(inherited, name+java) {
						q.Type = types.IntType.Nullable() // and for E : Int, over a list class's
					}
					if name == "remove" && st.C.KotlinName == "kotlin/collections/MutableCollection" && types.Unboxed(q.Type) && desc(q.Type) == "I" &&
						(!q.Type.IsParam() || list && hasInherited(inherited, name+java)) {
						q.Type = types.Boxed(q.Type) // and for a value class over an Int
					}
				}
				for i, pi := range sb.params {
					nullable[i] = types.MayBeNull(params[pi].Type)
				}
				vret := viewRet(s, f.Ret)
				view, ok := safeDesc(params, vret)
				vname := viewName(name, params, vret)
				if ok {
					// The class's override, whose checked parameters may
					// be Objects: as with kotlinc, it returns the bridge's
					// result for a null instead of checking it.
					guard := collMethod{kind: collGuard, name: vname, desc: view, safe: sb}
					if !guarded[guard.name+guard.desc] {
						guarded[guard.name+guard.desc] = true
						out = append(out, guard)
					}
				}
				if !ok || view == java && vname == name {
					continue // generic: the Object parameter is the class's too
				}
				unboxed := vname + "(I)Z" // the class's own remove(E), or a superclass's
				if !has(vname + view) {
					switch {
					case name == "remove" && len(params) == 1 && params[0].Type != unboxedElem(params[0].Type) && has(unboxed):
						// kc's override of it takes the element unboxed.
						q := *params[0]
						q.Type = unboxedElem(q.Type)
						add(collMethod{kind: collBridge, name: vname, desc: view, target: unboxed, params: []*types.VarSym{&q}})
					case hasInherited(inherited, name+java) || platform:
						add(collMethod{kind: collSpecialized, name: vname, desc: view, target: name + java, params: params, ret: vret})
					case cls.Abstract:
						add(collMethod{kind: collAbstract, name: vname, desc: view})
					}
				}
				// The bridge with Java's descriptor, and if the result's
				// type differs, one with the class's result type.
				descs := []string{java}
				if r := view[strings.IndexByte(view, ')'):]; r != java[strings.IndexByte(java, ')'):] {
					// The class's types, but Object for the checked ones.
					vps := cf.DescParams(view)
					for _, pi := range sb.params {
						vps[pi] = "Ljava/lang/Object;"
					}
					descs = append(descs, "("+strings.Join(vps, "")+r)
				}
				for i, d := range descs {
					if d == view && vname == name && i > 0 {
						continue // the class's own member: get(Object)Integer
					}
					if final, ok := inherited[name+d]; ok && final || own[name+d] {
						continue
					}
					add(collMethod{kind: collSafeBridge, name: name, desc: d, target: vname + view, safe: sb, nullable: nullable,
						synthetic: i == 0 && len(descs) > 1, erased: i == 0, params: params, ret: vret})
				}
			}
		}
	}

	// Stubs of the mutable types' members, for the most specific read-only
	// types (List, but not its Collection) whose mutable ones the class
	// doesn't implement.
	inner := map[*types.ClassSym]bool{}
	for _, st := range supers {
		for _, sup := range mappedSupers(st.C) {
			inner[sup.C] = true
		}
	}
	defaults := interfaceMethods(cls)
	for _, st := range supers {
		m := st.C.Mutable
		if m == nil || inSupers[m] || bySuper[st.C] || inner[st.C] {
			continue
		}
		m.Ensure()
		s := types.Subst{}
		for i, p := range m.TypeParams {
			if i < st.A.Len() {
				s[p] = st.A.Get(i)
			}
		}
		// By name: the class file doesn't depend on the map's order.
		for _, name := range slices.Sorted(maps.Keys(m.Methods)) {
			for _, f := range m.Methods[name] {
				if f.Static || f.Platform && !mutating[f.Name] || f.Owner != m {
					continue
				}
				params := viewParams(s, f)
				for i, p := range f.Params {
					if q := params[i]; f.Platform && p.Type.IsParam() && q.Type.IsPrimitive() {
						q.Type = q.Type.Nullable() // Java's K, a platform type
					}
				}
				erased := funDesc(f)
				vret := viewRet(s, f.Ret)
				view, ok := safeDesc(params, vret)
				vname := viewName(f.JVM(), params, vret)
				if !ok || f.Platform && f.Name == "remove" {
					view, vname = erased, f.JVM() // Java's remove(key, value) only
				} else if f.Name == "remove" && allParams(f) {
					// remove(E) and remove(K, V) are Java's remove(Object)
					// and remove(Object, Object), as contains(E) is.
					view = erased[:strings.IndexByte(erased, ')')] + view[strings.IndexByte(view, ')'):]
					vname = viewName(f.JVM(), erasedParams(len(params)), vret)
				}
				for _, nd := range []string{vname + view, f.JVM() + erased} {
					if !has(nd) && !defaults[nd] {
						at := strings.IndexByte(nd, '(')
						add(collMethod{kind: collStub, name: nd[:at], desc: nd[at:], synthetic: nd != vname+view,
							fun: f, params: params, ret: vret})
					}
				}
			}
		}
	}

	// toArray, for Java's Collection.
	for _, st := range supers {
		if st.C.KotlinName != "kotlin/collections/Collection" || bySuper[st.C] {
			continue
		}
		for _, d := range []string{"()[Ljava/lang/Object;", "([Ljava/lang/Object;)[Ljava/lang/Object;"} {
			if !has("toArray" + d) {
				add(collMethod{kind: collToArray, name: "toArray", desc: d})
			}
		}
	}
	return out
}

// mutating are the members of Java's collection interfaces that change
// the collection, which Kotlin's read-only types don't have.
var mutating = map[string]bool{
	"add": true, "addAll": true, "remove": true, "removeAll": true, "retainAll": true, "removeIf": true,
	"clear": true, "set": true, "replaceAll": true, "sort": true, "put": true, "putAll": true,
	"putIfAbsent": true, "compute": true, "computeIfAbsent": true, "computeIfPresent": true,
	"merge": true, "replace": true, "setValue": true, "addFirst": true, "addLast": true,
	"removeFirst": true, "removeLast": true,
}

// isBridge reports whether the method nd of cls is a bridge of one of
// its overrides, which a collection member replaces.
func isBridge(cls *types.ClassSym, nd string) bool {
	for _, fs := range cls.Methods {
		for _, f := range fs {
			if f.Owner == cls && contains(f.Bridges, nd) {
				return true
			}
		}
	}
	for _, p := range cls.Props {
		if p.Owner == cls && contains(p.Bridges, nd) {
			return true
		}
	}
	return false
}

func contains(xs []string, x string) bool {
	for _, y := range xs {
		if y == x {
			return true
		}
	}
	return false
}

func hasInherited(inherited map[string]bool, nd string) bool {
	_, ok := inherited[nd]
	return ok
}

// safeDesc returns the descriptor of a member of a collection type with
// these parameters and result, as a class sees it, or false if a type has
// none.
func safeDesc(params []*types.VarSym, ret types.Type) (string, bool) {
	d, ok := types.MethodDesc(params, ret)
	return d, ok
}

// viewRet returns a member's result type as a class sees it: boxed if
// the member declares it with a type parameter, as kotlinc boxes it. A
// V? that is Unit is kotlin.Unit, as Map<K, Unit>'s get returns, and a V
// that is Unit is void, as its getOrDefault.
func viewRet(s types.Subst, ret types.Type) types.Type {
	r := s.Apply(ret)
	if ret.IsParam() && r.P && !ret.N && types.IsValue(types.HeldAs(r)) {
		r = r.NonNull() // see viewParams
	}
	if ret.IsParam() && r.IsPrimitive() {
		r = r.Nullable()
	}
	if ret.IsParam() && ret.N && r.K == types.Unit {
		r = types.ClassType(unitClass).Nullable()
	}
	return r
}

// unitClass is kotlin.Unit's class, for descriptors.
var unitClass = &types.ClassSym{Name: "kotlin/Unit", Object: true}

// unboxedElem returns t, the type of the element that remove takes boxed,
// as an Integer, unboxed: Int, or the value class over an Int.
func unboxedElem(t types.Type) types.Type {
	if t.K == types.Int {
		return t.NonNull()
	}
	t.B = false
	return t
}

// erasedParams returns n parameters of type Any?.
func erasedParams(n int) []*types.VarSym {
	ps := make([]*types.VarSym, n)
	for i := range ps {
		ps[i] = &types.VarSym{Type: types.AnyType.Nullable()}
	}
	return ps
}

// allParams reports whether f's parameters' types are type parameters.
func allParams(f *types.FunSym) bool {
	for _, p := range f.Params {
		if !p.Type.IsParam() {
			return false
		}
	}
	return len(f.Params) > 0
}

// collectionMarkers returns the marker interfaces of a class or interface
// that implements Kotlin's collection types directly: KMappedMarker for
// the read-only ones, and one for each mutable one, KMutableList.
func collectionMarkers(cls *types.ClassSym) []string {
	var out []string
	if directlyMapped(cls) {
		out = append(out, "kotlin/jvm/internal/markers/KMappedMarker")
	}
	for _, st := range cls.Supers {
		if c := st.C; c != nil && c.Java != nil && c.ReadOnly != nil {
			name := strings.TrimPrefix(c.KotlinName, "kotlin/collections/")
			name = strings.ReplaceAll(strings.Replace(name, "MutableMap.MutableEntry", "MutableMap$Entry", 1), ".", "$")
			out = append(out, "kotlin/jvm/internal/markers/K"+name)
		}
	}
	return out
}

// collectionMembers writes the methods class cls gets for its Kotlin
// collection types.
func (g *gen) collectionMembers(cls *types.ClassSym) {
	for _, m := range g.cache().collectionMethods(cls) {
		at := g.cls.NumMethods()
		switch m.kind {
		case collAbstract:
			g.cls.AddAbstractMethod(cf.AccPublic|cf.AccAbstract, m.name, m.desc)
		case collRenamed:
			g.collBridge(m, cf.AccPublic|cf.AccFinal|cf.AccBridge)
		case collBridge:
			g.collBridge(m, cf.AccPublic|cf.AccSynthetic|cf.AccBridge)
		case collSpecialized:
			g.collSpecialized(cls, m)
		case collSafeBridge:
			g.collSafeBridge(m)
			g.markSynthetic(m)
		case collStub:
			g.collStub(m)
			g.markSynthetic(m)
		case collToArray:
			g.collToArray(m)
		}
		if g.shared.opts.JavaParameters && g.cls.NumMethods() == at+1 {
			name, _, _ := strings.Cut(m.name, "-")
			g.cls.LastMethod().NameParams(collParams(name, m.desc)...)
		}
	}
}

// markSynthetic marks the method just written for m synthetic, as a
// bridge, if m.synthetic is set.
func (g *gen) markSynthetic(m collMethod) {
	if m.synthetic {
		g.cls.LastMethod().AddAccess(cf.AccSynthetic | cf.AccBridge)
	}
}

// collMethodStart starts method m and allocates its parameters' locals,
// which it returns with their descriptors.
func (g *gen) collMethodStart(access uint16, name, d string) ([]int, []string) {
	g.code = g.cls.NewMethod(access, name, d)
	g.code.AllocLocal("L" + g.owner.Name + ";")
	ps := cf.DescParams(d)
	slots := make([]int, len(ps))
	for i, pd := range ps {
		slots[i] = g.code.AllocLocal(pd)
	}
	return slots, ps
}

// collBridge writes a bridge to the method m.target with the same
// parameters, converting the arguments and the result.
func (g *gen) collBridge(m collMethod, access uint16) {
	slots, ps := g.collMethodStart(access, m.name, m.desc)
	g.cls.Throws(declaredThrows(g.owner, m.target)...)
	target := m.target[strings.IndexByte(m.target, '('):]
	if access&cf.AccSynthetic == 0 && target == m.desc {
		// keySet() for getKeys(): the Kotlin member's signature.
		if s := g.cls.MethodSignature(m.target[:strings.IndexByte(m.target, '(')], target); s != "" {
			g.cls.LastMethod().SetSignature(s)
		}
	}
	tps := cf.DescParams(target)
	g.code.Local(cf.ALOAD, 0)
	for i, pd := range ps {
		g.code.Local(loadOpOf(pd), slots[i])
		if t := m.param(i); types.Unboxed(t) && pd != tps[i] {
			g.castErased(types.AnyType.Nullable(), t)
			continue
		}
		g.convertDesc(pd, tps[i])
	}
	g.invokeVirtual(g.owner, m.target[:strings.IndexByte(m.target, '(')], target)
	ret, tret := cf.RetDesc(m.desc), cf.RetDesc(target)
	if ret == "V" && tret != "V" {
		g.code.Op(cf.POP) // the V that is Unit
	}
	g.collResult(m, tret, ret)
	g.code.Op(returnOpOf(ret))
	g.check()
}

// collResult converts the result of method m's target, of descriptor from,
// to m's own, to: one of the two may hold a value class's value unboxed.
func (g *gen) collResult(m collMethod, from, to string) {
	switch {
	case !types.Unboxed(m.ret) || from == to && m.kind != collSpecialized:
		g.convertDesc(from, to)
	case m.kind == collSpecialized:
		g.castErased(types.AnyType.Nullable(), m.ret) // the superclass's, erased
	default:
		g.boxValue(m.ret)
	}
}

// declaredThrows returns the checked exceptions of the function that cls
// declares with JVM name and descriptor nd, which a special bridge such
// as contains(Object) declares too, as kotlinc copies @Throws onto it
// from its target: the overridden member, Kotlin's built-in, has none. A
// target that cls inherits gives none, as kotlinc copies nothing then.
func declaredThrows(cls *types.ClassSym, nd string) []string {
	name := nd[:strings.IndexByte(nd, '(')]
	for _, fs := range cls.Methods {
		for _, f := range fs {
			if f.Owner == cls && f.JVM() == name && f.JVM()+funDesc(f) == nd {
				return f.Throws
			}
		}
	}
	return nil
}

// collSpecialized writes a member with the class's parameter types that
// calls the superclass's member with Java's, boxing its arguments.
func (g *gen) collSpecialized(cls *types.ClassSym, m collMethod) {
	slots, ps := g.collMethodStart(cf.AccPublic|cf.AccBridge, m.name, m.desc)
	target := m.target[strings.IndexByte(m.target, '('):]
	tps := cf.DescParams(target)
	g.code.Local(cf.ALOAD, 0)
	for i, pd := range ps {
		g.code.Local(loadOpOf(pd), slots[i])
		if t := m.param(i); types.Unboxed(t) {
			g.boxValue(t)
			continue
		}
		g.convertDesc(pd, tps[i])
	}
	g.invokeSpecial(cls.Super, m.target[:strings.IndexByte(m.target, '(')], target)
	ret, tret := cf.RetDesc(m.desc), cf.RetDesc(target)
	g.collResult(m, tret, ret)
	g.code.Op(returnOpOf(ret))
	g.check()
}

// collSafeBridge writes a final type-safe bridge: for an argument that
// isn't of the type the class gives the parameter, it returns kotlinc's
// result; otherwise it calls the member with that type.
func (g *gen) collSafeBridge(m collMethod) {
	slots, ps := g.collMethodStart(cf.AccPublic|cf.AccFinal|cf.AccBridge, m.name, m.desc)
	g.cls.Throws(declaredThrows(g.owner, m.target)...)
	target := m.target[strings.IndexByte(m.target, '('):]
	tps := cf.DescParams(target)
	ret := cf.RetDesc(m.desc)
	for i, pi := range m.safe.params {
		t := tps[pi]
		box := t
		if len(t) == 1 {
			box = "L" + boxClass(types.DescKind(t[0])) + ";"
		}
		if v := types.HeldAs(m.param(pi)); types.IsValue(v) {
			box = types.BoxedDesc(v)
		}
		if box == "Ljava/lang/Object;" {
			continue
		}
		ok := cf.NewLabel()
		g.code.Local(cf.ALOAD, slots[pi])
		if m.nullable[i] {
			g.code.Jump(cf.IFNULL, ok)
			g.code.Local(cf.ALOAD, slots[pi])
		}
		g.code.InstanceOf(strings.TrimSuffix(strings.TrimPrefix(box, "L"), ";"))
		g.code.Jump(cf.IFNE, ok)
		switch m.safe.result {
		case falseResult:
			g.code.Iconst(0)
		case minusOne:
			g.code.Iconst(-1)
		case nullResult:
			g.code.Op(cf.ACONST_NULL)
		case defaultArg:
			if last := len(ps) - 1; ret != "V" {
				g.code.Local(loadOpOf(ps[last]), slots[last])
				g.convertDesc(ps[last], ret)
			}
		}
		g.code.Op(returnOpOf(ret))
		g.code.Place(ok)
	}
	g.code.Local(cf.ALOAD, 0)
	for i, pd := range ps {
		g.code.Local(loadOpOf(pd), slots[i])
		if t := m.param(i); types.Unboxed(t) && (m.erased || slices.Contains(m.safe.params, i)) {
			g.castErased(types.AnyType.Nullable(), t)
			continue
		}
		g.convertDesc(pd, tps[i])
	}
	g.invokeVirtual(g.owner, m.target[:strings.IndexByte(m.target, '(')], target)
	g.collResult(m, cf.RetDesc(target), ret)
	g.code.Op(returnOpOf(ret))
	g.check()
}

// collGuard returns params, without the parameters of function sym, which
// is being generated, that kotlinc doesn't check: the Object parameters of
// an override of a member with a type-safe bridge, as Map's get(Any). For
// a null argument, as with kotlinc, the override returns the bridge's
// result instead.
func (g *gen) collGuard(sym *types.FunSym, params []*types.VarSym) []*types.VarSym {
	if g.owner == nil || sym.Owner != g.owner || sym.Static {
		return params
	}
	nd := g.code.Name() + g.code.Desc()
	for _, m := range g.cache().collectionMethods(g.owner) {
		if m.kind != collGuard || m.name+m.desc != nd {
			continue
		}
		ps := cf.DescParams(m.desc)
		var out []*types.VarSym
		for _, p := range params {
			guard := false
			for _, pi := range m.safe.params {
				if pi < len(sym.Params) && sym.Params[pi] == p && ps[pi] == "Ljava/lang/Object;" && checked(p.Type) {
					guard = true
				}
			}
			if !guard {
				out = append(out, p)
				continue
			}
			ok := cf.NewLabel()
			g.code.Local(cf.ALOAD, g.slot(p))
			g.code.Jump(cf.IFNONNULL, ok)
			g.safeResult(m, ps)
			g.code.Place(ok)
		}
		return out
	}
	return params
}

// safeResult returns what type-safe bridge m returns for an argument of
// another type; ps are its parameters' descriptors.
func (g *gen) safeResult(m collMethod, ps []string) {
	ret := cf.RetDesc(m.desc)
	switch m.safe.result {
	case falseResult:
		g.code.Iconst(0)
	case minusOne:
		g.code.Iconst(-1)
	case nullResult:
		g.code.Op(cf.ACONST_NULL)
	case defaultArg:
		last := len(ps) - 1
		slot := 1
		for _, pd := range ps[:last] {
			slot += cf.KindOf(pd).Size
		}
		g.code.Local(loadOpOf(ps[last]), slot)
		g.convertDesc(ps[last], ret)
	}
	g.code.Op(returnOpOf(ret))
}

// collStub writes a stub of a mutable collection's member, which throws.
func (g *gen) collStub(m collMethod) {
	g.collMethodStart(cf.AccPublic, m.name, m.desc)
	if m.fun != nil && !m.synthetic {
		var ps []sigPart
		special := specialParams(m.fun.Name, m.fun.Ret, m.params)
		for i, p := range m.params {
			ps = append(ps, sigPart{t: p.Type, erase: special[i] == erasedParam, anyColl: special[i] == anyCollection})
		}
		if s := methodSig(nil, ps, typedPart(m.ret, nil), m.desc, 0, inParam); s != "" {
			g.cls.LastMethod().SetSignature(s)
		}
	}
	g.code.New("java/lang/UnsupportedOperationException")
	g.code.Op(cf.DUP)
	g.code.Sconst(readOnlyMsg)
	g.code.Invoke(cf.INVOKESPECIAL, "java/lang/UnsupportedOperationException", "<init>", "(Ljava/lang/String;)V")
	g.code.Op(cf.ATHROW)
	g.check()
}

// collToArray writes toArray() or toArray(T[]) of a Collection, as kotlinc
// does: through the standard library's CollectionToArray.
func (g *gen) collToArray(m collMethod) {
	slots, _ := g.collMethodStart(cf.AccPublic, m.name, m.desc)
	if len(slots) == 1 {
		g.cls.LastMethod().SetSignature("<T:Ljava/lang/Object;>([TT;)[TT;") // Java's
	}
	const toArray = "kotlin/jvm/internal/CollectionToArray"
	if len(slots) == 0 {
		g.code.Local(cf.ALOAD, 0)
		g.code.Invoke(cf.INVOKESTATIC, toArray, "toArray", "(Ljava/util/Collection;)[Ljava/lang/Object;")
	} else {
		g.checkParam(slots[0], types.ArrayOf(types.AnyType.Nullable()), "array")
		g.code.Local(cf.ALOAD, 0)
		g.code.Local(cf.ALOAD, slots[0])
		g.code.Invoke(cf.INVOKESTATIC, toArray, "toArray", "(Ljava/util/Collection;[Ljava/lang/Object;)[Ljava/lang/Object;")
	}
	g.code.Op(cf.ARETURN)
	g.check()
}

// collectionBridge reports whether an override's bridge nd of class cls
// isn't written: a collection member replaces it, or a superclass has the
// method as final.
func (cc *Cache) collectionBridge(cls *types.ClassSym, nd string) bool {
	if final, ok := cc.superMethods(cls)[nd]; ok && final {
		return true
	}
	for _, m := range cc.collectionMethods(cls) {
		if m.kind != collGuard && m.name+m.desc == nd {
			return true
		}
	}
	return false
}
