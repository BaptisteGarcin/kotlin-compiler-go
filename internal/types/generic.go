package types

import (
	"slices"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/barteo/kotlin-compiler-go/internal/cmap"
)

// Variance is the variance of a type parameter or of a type argument.
type Variance uint8

const (
	Inv  Variance = iota
	Out           // out T, or ? extends T in Java
	In            // in T, or ? super T in Java
	Star          // *, or ? in Java
)

func (v Variance) String() string {
	switch v {
	case Out:
		return "out"
	case In:
		return "in"
	case Star:
		return "*"
	}
	return ""
}

// Arg is a type argument: a type with a use-site projection. T is unused
// for Star.
type Arg struct {
	V Variance
	T Type
	// Raw is set in the substitution of a raw Java type's parameter,
	// whose members Kotlin erases: the parameter is T, its erasure, and
	// the members' generic types are raw, as List<T> is List.
	Raw bool
}

func (a Arg) String() string {
	switch a.V {
	case Star:
		return "*"
	case Out, In:
		return a.V.String() + " " + a.T.String()
	}
	return a.T.String()
}

// Args is an interned list of type arguments. Equal lists share one
// *Args, so types that carry arguments can still be compared with ==.
type Args struct {
	List  []Arg
	param *TypeParamSym // set instead of List in a parameter's own Args
	// life is how long the longest-lived part the list holds lives: see
	// MakeArgs.
	life life
	// lists holds the interned lists whose table is this one's: see
	// MakeArgs.
	lists argsTable
}

// A list of arguments is its first argument, the head, before the list of
// the others, the tail (nil for a list of one).
type argsKey struct {
	head Arg
	tail *Args
}

// Interning. Equal lists must share one *Args for as long as either is in
// use, but a table of every list that lives as long as the process keeps
// every compilation's symbols after it is done, and through their loaders
// the classes and metadata it read: a process that compiles many times,
// as the tests do, grows without bound.
//
// So a list is kept in a table that belongs to one of its parts, which
// the list can't outlive: its tail, its head type's arguments and its
// head type's class. The table is that of the part that lives the
// shortest (life), so that the table doesn't keep the others: a symbol of
// one compilation lives as long as it, one of the class path as long as
// the library that loads it, which serves compilation after compilation
// (analysis/ka), and those that package-level variables declare for all
// compilations (see ClassSym.Global and TypeParamSym.Global) as long as
// the process. Equal lists have the same parts, so they are found in the
// same table, and a list is collected with the part it belongs to. Lists
// of only the process's symbols and of types without symbols, such as
// Int, are in a table for the process, globalArgs.

// life is how long a symbol or a list lives, shortest last.
type life uint8

const (
	processLife life = iota
	libraryLife      // ClassSym.External, TypeParamSym.Library
	checkLife
)

func (c *ClassSym) life() life {
	switch {
	case c == nil || c.Global:
		return processLife
	case c.External && !c.Source:
		return libraryLife
	}
	return checkLife
}

func (p *TypeParamSym) life() life {
	switch {
	case p.Global:
		return processLife
	case p.Library:
		return libraryLife
	}
	return checkLife
}

func (a *Args) lifetime() life {
	if a == nil {
		return processLife
	}
	return a.life
}

// argsTable interns lists of arguments. Checking looks lists up far more
// often than it adds them. It is allocated on first use: most symbols
// and lists hold no table.
type argsTable struct{ m atomic.Pointer[argsMap] }

// argsMap is the table of an argsTable: argsKey -> *Args.
type argsMap = cmap.Map[argsKey, *Args]

func (t *argsTable) get() *argsMap {
	if m := t.m.Load(); m != nil {
		return m
	}
	t.m.CompareAndSwap(nil, new(argsMap))
	return t.m.Load()
}

// globalArgs interns the lists that hold no local symbols.
var globalArgs argsMap

// table returns the table that interns the list k, and how long the list
// lives.
func (k *argsKey) table() (*argsMap, life) {
	tab, l := &globalArgs, processLife
	if a := k.tail; a.lifetime() > l {
		tab, l = a.lists.get(), a.life
	}
	if a := k.head.T.A; a.lifetime() > l {
		tab, l = a.lists.get(), a.life
	}
	if c := k.head.T.C; c.life() > l {
		tab, l = c.lists.get(), c.life()
	}
	return tab, l
}

// MakeArgs returns the interned list for args, or nil if it is empty.
func MakeArgs(args []Arg) *Args {
	var tail *Args
	for i := len(args) - 1; i >= 0; i-- {
		a := args[i]
		if a.V == Star {
			a.T = Type{}
		}
		k := argsKey{a, tail}
		tab, l := k.table()
		n, ok := tab.Load(k)
		if !ok {
			list := make([]Arg, 0, len(args)-i)
			list = append(list, a)
			if tail != nil {
				list = append(list, tail.List...)
			}
			n, _ = tab.LoadOrStore(k, &Args{List: list, life: l})
		}
		tail = n
	}
	return tail
}

// Len returns the number of arguments; a nil list has none.
func (a *Args) Len() int {
	if a == nil {
		return 0
	}
	return len(a.List)
}

// Get returns the i-th argument.
func (a *Args) Get(i int) Arg { return a.List[i] }

// TypeParamSym is a type parameter of a class or function. Inference
// creates a copy of each parameter of a call's callee as a type variable,
// with Origin pointing to the parameter.
type TypeParamSym struct {
	Name   string
	Var    Variance // declaration-site variance: Inv, Out or In
	Bounds []Type   // upper bounds; none means Any?
	Index  int
	Owner  any // *ClassSym or *FunSym
	Origin *TypeParamSym
	// Reified is set on a reified type parameter of an inline function,
	// which a copy of its body knows.
	Reified bool
	// JavaNotNull is set on a Java type parameter whose only bound is
	// annotated not-null, T extends @NotNull Object: its bound isn't a
	// platform type and nor are its uses in its class's or method's
	// members, as in K2.
	JavaNotNull bool
	// JavaMarked is set with JavaNotNull where jSpecify's null-marked
	// code, not an annotation, makes the bound non-null: T in a
	// @NullMarked class. Its uses there aren't platform types either,
	// but in its @NullUnmarked members they are.
	JavaMarked bool
	// JavaNullableBound is set on a Java type parameter whose only bound
	// is Object annotated nullable, T extends @Nullable Object: the call's
	// explicit type argument for it is no flexible type in the types of
	// its parameters, as in K2, so foo9<String>(JavaBox(null)) of a
	// foo9(JavaBox<T>) doesn't fit.
	JavaNullableBound bool
	// WarnBound is what the Java annotations kotlinc only warns by make
	// the bound of a Java type parameter: WarnNotNull in code null-marked
	// by them where it isn't annotated nullable or unspecified, whose
	// uses there are T & Any for warnings, and whose arguments that
	// aren't of it are UPPER_BOUND_VIOLATED_BASED_ON_JAVA_ANNOTATIONS;
	// WarnNullable where it is annotated nullable, whose uses are as its
	// argument is.
	WarnBound WarnNull
	// WarnBoundMut is what the Java mutability annotations kotlinc only
	// warns by make the bound of a Java class's type parameter, a Java
	// collection: the mutability, for warnings, of a value of a type
	// that captures *, b.t of a B<*> whose T is @Unmodifiable List<String>.
	WarnBoundMut WarnMut
	// OnlyInput is set on a parameter annotated @kotlin.internal.OnlyInputTypes,
	// as T of contains(element: T): what a call infers for it must be the
	// type of one of its inputs.
	OnlyInput bool
	// Global is set on a parameter of a symbol that a package-level
	// variable declares for all compilations in the process, such as
	// kotlin.Array's T: see MakeArgs.
	Global bool
	// Library is set on a parameter of a symbol of the class path, which
	// lives as long as the library that loads it: see MakeArgs.
	Library bool
	// Intersection is set on the parameter that stands for an
	// intersection type, A & B, a value that is each of its Bounds: see
	// Intersect. It has no Owner, and erases as a parameter does.
	Intersection bool
	// ApproxBound, of an intersection that a call infers for a type
	// parameter with a bound, is that bound, which a declaration's type
	// approximates the intersection to, as K2's upperBoundForApproximation:
	// CharSequence for the T : CharSequence of a StringBuilder and a
	// StringBuffer. Unbounded is the same intersection without it, which
	// a smart cast gives, as K2's makes a new intersection.
	ApproxBound, Unbounded Type
	// Union is set on the parameter that stands for a union type of rich
	// errors, A | E1 | E2: a value of the primary type, Bounds[0], which
	// may be nullable or Nothing, or of one of the error types after it.
	// It has no Owner, and erases as its primary type does. Its types
	// aren't nullable: the primary type is (see UnionParts).
	Union bool
	// Captured is set on the parameter that stands for K2's captured type
	// of a receiver's out projection in the result of a lambda's function
	// type (see check.capturedSubst), bounded by the projection's type.
	// It has no Owner either.
	Captured bool

	once sync.Once
	self *Args // what types of this parameter point to
}

// Redeclare makes p the type parameter q declares, keeping p, which the
// types of p refer to: see check.trial.
func (p *TypeParamSym) Redeclare(q *TypeParamSym) {
	p.Name, p.Var, p.Bounds, p.Index, p.Owner, p.Origin, p.Reified = q.Name, q.Var, q.Bounds, q.Index, q.Owner, q.Origin, q.Reified
	p.OnlyInput = q.OnlyInput
}

// Param returns the parameter or variable of a TypeParam or TypeVar type.
func (t Type) Param() *TypeParamSym { return t.A.param }

func (p *TypeParamSym) args() *Args {
	p.once.Do(func() { p.self = &Args{param: p, life: p.life()} })
	return p.self
}

// NullableBound reports whether a value of type T can be null: true unless
// one of its bounds is non-null.
func (p *TypeParamSym) NullableBound() bool {
	if p.Union {
		return MayBeNull(p.Bounds[0])
	}
	for _, b := range p.Bounds {
		if !MayBeNull(b) {
			return false
		}
	}
	return true
}

// ErasureBound returns the bound that T erases to, as with kotlinc: the
// first that is a class, not an interface, or else the first.
func (p *TypeParamSym) ErasureBound() Type {
	if p.Union {
		if b := p.Bounds[0]; b.K != Nothing && b.K != Null {
			return b
		}
		return AnyType.Nullable()
	}
	if len(p.Bounds) > 1 {
		for _, b := range p.Bounds {
			if b.K == Any || IsPrimitiveKind(b.K) && !p.Intersection {
				return b // kotlin.Any is a class, and so are Int and the others
			}
			if b.K == Class {
				b.C.Ensure()
				if !b.C.Interface {
					return b
				}
			}
		}
	}
	return p.Bound()
}

// Bound returns the first upper bound, or Any? if there is none.
func (p *TypeParamSym) Bound() Type {
	if len(p.Bounds) == 0 || p.Bounds[0].IsParam() && ParamCycle(p) {
		// No bound, or bounds that are each other's parameters, as Java
		// sources can declare (<A extends B, B extends A>): Any?.
		return AnyType.Nullable()
	}
	return p.Bounds[0]
}

// IsIntersection reports whether t is an intersection type, A & B.
func (t Type) IsIntersection() bool { return t.IsParam() && t.Param().Intersection }

// IsUnion reports whether t is a union type of rich errors, A | E.
func (t Type) IsUnion() bool { return t.K == TypeParam && t.Param().Union }

// UnionParts returns the primary type of union type t, nullable if t is,
// and its error types.
func UnionParts(t Type) (Type, []Type) {
	bs := t.Param().Bounds
	prim := bs[0]
	if t.N || t.P {
		prim = prim.Nullable()
	}
	return prim, bs[1:]
}

// Approx returns t without an intersection type at its top, for what has
// none, as a signature or a KType: the component it erases to. The
// checker gives declarations their common supertype instead.
func Approx(t Type) Type {
	if !t.IsIntersection() {
		return t
	}
	return withFlags(t.Param().ErasureBound(), t)
}

// ParamType returns the type T for a type parameter T.
func ParamType(p *TypeParamSym) Type { return Type{K: TypeParam, A: p.args()} }

// ParamErrorType returns the error type of type parameter p used where
// its class must be known, as T::class of a T that isn't reified: as K2's
// error type, it names p.
func ParamErrorType(p *TypeParamSym) Type { return Type{K: Invalid, A: p.args()} }

// ErrorParam returns the type parameter a ParamErrorType names, or nil.
func (t Type) ErrorParam() *TypeParamSym {
	if t.K != Invalid || t.A == nil {
		return nil
	}
	return t.A.param
}

// VarType returns the type of an inference variable.
func VarType(p *TypeParamSym) Type { return Type{K: TypeVar, A: p.args()} }

// GenericType returns c with the given type arguments.
func GenericType(c *ClassSym, args []Arg) Type {
	return Type{K: Class, C: c, A: MakeArgs(args)}
}

// IsParam reports whether t is a type parameter or an inference variable.
func (t Type) IsParam() bool { return t.K == TypeParam || t.K == TypeVar }

// MayBeNull reports whether a value of type t can be null. A type
// parameter can be null unless it is bounded by a non-null type.
func MayBeNull(t Type) bool {
	if t.N {
		return true
	}
	return t.IsParam() && !t.D && t.Param().NullableBound()
}

// AcceptsNull reports whether null can be assigned to type t: a nullable
// or platform type, but not a type parameter such as T, which might stand
// for a non-null type.
func AcceptsNull(t Type) bool {
	return t.N || t.K == Invalid || t.IsUnion() && AcceptsNull(t.Param().Bounds[0])
}

// HeldAs returns the type that values of t, a type parameter bounded by a
// primitive type or a value class, as T of <T : Int> or <T : V>, are held
// as on the JVM, or t: as kotlinc, whose erasure of T is the bound itself,
// an int for a T : Int and an Integer for its T?, and a V, unboxed, for a
// T : V and a V? for its T? or for a T : V?. A T : Int? is an Integer, as
// is the value of an intersection or a union type, but for V & T, what a
// smart cast of a T to V gives it, which is a V.
func HeldAs(t Type) Type {
	if t.K != TypeParam {
		return t
	}
	b := t.NonNull()
	null := false // whether a bound is nullable
	for b.K == TypeParam {
		p := b.Param()
		if p.Intersection && len(p.Bounds) == 2 && IsValue(p.Bounds[0]) && p.Bounds[1].K == TypeParam {
			null = null || b.N
			b = p.Bounds[0]
			break
		}
		if p.Intersection || p.Union || ParamCycle(p) {
			return t
		}
		null = null || b.N
		b = p.ErasureBound()
	}
	if IsValue(b) {
		// Of a T & Any too: K2's T & Any of a T : V? is held as V?, which
		// is the box where V? isn't unboxed.
		if null || t.N {
			return b.Nullable()
		}
		return b
	}
	if null || b.N || !IsPrimitiveKind(b.K) {
		return t
	}
	if t.N {
		return b.Nullable()
	}
	return b
}

// Erase returns the type t has on the JVM: a type parameter becomes its
// first bound, or kotlin.Unit's class for Unit, and type arguments are
// dropped. A reference stands for a type parameter's value but for one
// bounded by a primitive type or a value class: see HeldAs.
func Erase(t Type) Type {
	switch t.K {
	case TypeParam, TypeVar:
		if b := HeldAs(t); IsPrimitiveKind(b.K) || Unboxed(b) {
			return b
		}
		b := Erase(t.Param().ErasureBound())
		if b.K == Unit {
			b = ClassType(unitObject) // R : Unit holds the kotlin.Unit object
		}
		if IsValue(b) {
			b = Boxed(b)
		}
		return b.Nullable()
	case Class:
		if t.C == ArrayClass && t.A != nil {
			// An array keeps its element type: its erasure is a JVM array.
			elem := AnyType.Nullable()
			if a := t.A.Get(0); a.V == Inv || a.V == Out {
				elem = Erase(a.T)
			}
			t.A = MakeArgs([]Arg{{T: elem}})
			break
		}
		t.A = nil
	}
	return t
}

// Has reports whether f holds for t or any type nested in its arguments.
func (t Type) Has(f func(Type) bool) bool {
	if f(t) {
		return true
	}
	if t.A != nil {
		for _, a := range t.A.List {
			if a.V != Star && a.T.Has(f) {
				return true
			}
		}
	}
	return false
}

// HasVars reports whether t mentions an inference variable.
func (t Type) HasVars() bool {
	if t.K != TypeVar && t.A == nil {
		return false
	}
	return t.Has(func(u Type) bool { return u.K == TypeVar })
}

// HasParams reports whether t mentions a type parameter.
func (t Type) HasParams() bool {
	if t.K != TypeParam && t.A == nil {
		return false
	}
	return t.Has(func(u Type) bool { return u.K == TypeParam })
}

// Subst maps type parameters (or inference variables) to type arguments.
type Subst map[*TypeParamSym]Arg

// Apply substitutes s in a type read from a declaration, such as a return
// type or a property's type (an out position).
func (s Subst) Apply(t Type) Type { return s.apply(t, Out) }

// ApplyIn substitutes s in a type written to, such as a parameter's type
// (an in position). Projections there give Nothing: nothing can be passed
// to Box<out T>.set(T).
func (s Subst) ApplyIn(t Type) Type { return s.apply(t, In) }

// ApplyArg substitutes s in the type of a parameter that an argument is
// passed for, which takes a value written to it as ApplyIn does, except
// where a parameter is an invariant argument of the type itself: there
// the projection replacing it is the argument's own captured type, so
// Array<T> with T := out Int takes the Array<out Int> it was captured
// from, but Array<Array<T>> no Array<Array<out Int>>.
func (s Subst) ApplyArg(t Type) Type {
	if len(s) == 0 || t.K != Class || t.A == nil {
		return s.apply(t, In)
	}
	r := s.apply(t, In)
	if r.K != Class || r.A == nil || r.A.Len() != t.A.Len() {
		return r
	}
	var args []Arg
	for i, a := range t.A.List {
		if a.V != Inv || !a.T.IsParam() {
			continue
		}
		if c, ok := s[a.T.Param()]; ok && (c.V == Out || c.V == In) {
			if args == nil {
				args = slices.Clone(r.A.List)
			}
			args[i] = Arg{V: c.V, T: withFlags(c.T, a.T)}
		}
	}
	if args != nil {
		r.A = MakeArgs(args)
	}
	return r
}

// ApplyParam is ApplyIn for the type of a parameter that a call passes an
// argument to, where an invariant argument that a star or an in
// projection replaces is the receiver's captured type, which takes no
// argument of another type: KC<*>.set(w: Wrapper<E>) takes no
// Wrapper<String>. An assignment and a property reference's setter,
// which K2 types with the projection approximated (KT-51045 and
// MUTABLE_PROPERTY_WITH_CAPTURED_TYPE), take ApplyIn's.
func (s Subst) ApplyParam(t Type) Type {
	t, _ = s.applyA(t, In, substParam)
	return t
}

// A substMode says how a substitution approximates projections.
type substMode uint8

const (
	substApprox substMode = iota // as a type read or written to
	substExact                   // not at all, as a type alias's arguments
	substParam                   // as a call's parameter (ApplyParam)
)

func (s Subst) apply(t Type, pos Variance) Type {
	t, _ = s.applyA(t, pos, substApprox)
	return t
}

// ApplyExact substitutes without approximating projections, as a type
// alias's arguments are: Array2D<out Number> for Array<Array<T>> is
// Array<Array<out Number>>.
func (s Subst) ApplyExact(t Type) Type {
	t, _ = s.applyA(t, Out, substExact)
	return t
}

// applyA is apply, also reporting whether it approximated a captured
// projection, a parameter replaced by an out or in argument: in a type
// read, an invariant argument that holds one is then out projected, as
// Kotlin approximates Array<Array<C>> for C, the capture of out Int, by
// Array<out Array<out Int>>.
func (s Subst) applyA(t Type, pos Variance, mode substMode) (Type, bool) {
	if len(s) == 0 {
		return t, false
	}
	switch t.K {
	case TypeParam, TypeVar:
		a, ok := s[t.Param()]
		if !ok {
			return t, false
		}
		if a.Raw {
			if p := t.Param(); javaOwned(p) && (p.JavaMarked || p.JavaNullableBound) {
				// jSpecify's null-marked bound, or one annotated
				// @Nullable: the erasure is the bound as they make it, Any
				// or Any?, and a platform type only where the use is one,
				// as K2 reads a raw type's members: consume(T) of a raw
				// type takes no null where T is null-marked.
				b := a.T.NonNull()
				if p.JavaNullableBound {
					b = b.Nullable()
				}
				return withFlags(b, t), false
			}
			if p := t.Param(); !t.P && !t.N && !jdkParam(p) && !(javaOwned(p) && !p.JavaNotNull && !t.D) {
				// An enhanced @NotNull T: its erasure, non-null. Not a T of
				// the JDK, which has no such annotations: there T is K2's
				// predefined enhancement, and a raw type's erasure Any!.
				return withFlags(a.T.NonNull(), t), false
			}
			return withFlags(a.T, t), false
		}
		var r Type
		switch {
		case a.V == Inv:
			r = a.T
			if t.K == TypeParam && !t.P && !t.N && t.Param().JavaNotNull && r.P && r.K != TypeVar && !(r.K == Class && r.C.ReadOnly != nil) {
				// A Java type parameter whose bound is annotated not-null,
				// or in jSpecify's null-marked code: K2 makes a platform
				// type its argument non-null, as AK of a Java class AK
				// extends SelfType<AK>.
				r = r.NonNull()
			}
		case pos == Out && a.V == Out:
			r = a.T
			if t.P && t.K == TypeVar && r.N && !r.P && r.K != Null && r.K != Nothing {
				// A Java F! read through the capture of out X?, as K2
				// approximates it: X!. F of wait(Future<F>) for a
				// CompletableFuture<*> of S : CharSequence?.
				r = r.Platform()
			}
		case pos == In && a.V == In:
			r = a.T
			if t.K == TypeParam && !t.P && !t.N && t.Param().JavaNotNull && r.P && r.K != TypeVar && !(r.K == Class && r.C.ReadOnly != nil) {
				// So is the capture of in X!, whose upper bound is the
				// parameter's, not null: consume(T) of a
				// TargetType<in String!> takes no null.
				r = r.NonNull()
			}
		case pos == In:
			return withFlags(NothingType, t), true // T? takes null
		case a.V == Star && pos == Out && recursiveStar(t.Param()):
			// A recursive bound is approximated with a star for the
			// parameter, as kotlinc does: T of A<*> for A<T : A<T?>?> is
			// read as A<*>?, and of A<*, Int> for A<T : B<T, U>, U> as
			// B<*, Int>.
			p := t.Param()
			r = s.apply(starred(p.Bounds[0], map[*TypeParamSym]bool{p: true}), Out)
		case a.V == Star && pos == Out && ParamCycle(t.Param()):
			// Bounds that are each other's parameters, Java's <A extends
			// B, B extends A>, which kotlinc reads as Any!: substituting
			// the bound would never end.
			r = AnyType.Nullable().Platform()
		default: // reading through in or *: the parameter's bound
			r = s.apply(t.Param().Bound(), Out)
			if r.K == Class && r.A == nil && !r.C.Array && r.C.Raw() {
				// A raw bound, as B<E extends A>'s: the projection's
				// approximation is flexible, not raw, an A<Any!>.
				args := make([]Arg, len(r.C.TypeParams))
				for i, tp := range r.C.TypeParams {
					// Each parameter's bound, erased: a StubElement<T
					// extends CharSequence>'s is CharSequence!.
					b := tp.Bound()
					switch {
					case b.IsParam():
						b = AnyType
					case b.K == Class && !b.C.Array:
						b.A = nil
					}
					args[i] = Arg{T: b.Platform()}
				}
				r.A = MakeArgs(args)
				r = r.Platform()
			}
			if (t.P || !t.N && javaParam(t.Param())) && r.N && !r.P && !t.Param().JavaNullableBound {
				// A Java T!, or an enhanced T of a Java class, whose bound
				// is Any!: the value read has a platform type, as kotlinc's
				// capture of the projection. Supplier<*>'s get() is Any!.
				// Not one whose bound is annotated @Nullable Object: that
				// bound is Any?, and so is what is read.
				r = r.Platform()
			}
		}
		return withFlags(r, t), a.V == Out || a.V == In
	case Class:
		if t.A == nil {
			return t, false
		}
		if !t.C.Array && s.erases(t) {
			t.A = nil // raw, as Java erases it; an array is not
			return t, false
		}
		args := make([]Arg, len(t.A.List))
		changed, approx := false, false
		for i, a := range t.A.List {
			v := a.V
			if v == Inv && (pos == In || !a.T.IsParam() && a.T.A != nil || s.projected(a.T)) {
				v = declaredVar(t.C, i)
			}
			var ax bool
			args[i], ax = s.applyArgA(a, pos, v, mode)
			if ax && a.V == Inv && mode != substExact {
				switch dv := declaredVar(t.C, i); {
				case args[i].V == Inv && dv == Inv && pos == Out:
					args[i].V = Out
				case args[i].V == dv:
					args[i].V = Inv // List<out X> is List<X>
				}
			}
			approx = approx || ax
			if pos == In && args[i].V == Star && v == Out {
				// Written to through a star projection, a covariant
				// argument is Kotlin's captured type, which only Nothing
				// is a subtype of: Continuation<*>.resumeWith takes a
				// Result<Nothing>.
				args[i] = Arg{V: Out, T: withFlags(NothingType, a.T)}
			}
			changed = changed || args[i] != a
		}
		if !changed {
			return t, approx
		}
		t.A = MakeArgs(args)
		return t, approx
	}
	return t, false
}

// erases reports whether s is a raw type's substitution (see Arg.Raw),
// which erases the generic types of its members, as Java does, and t is
// one: a raw B's foo(Map<String, String>) takes a raw Map. As in K2, a
// type with a generic method's own parameter isn't: <E> foo(ML<E>) still
// takes an ML<E>.
//
// t is looked at first: a parameter of t that s doesn't replace by a raw
// argument answers without looking through s, which an inference's
// substitution, of all the variables fixed so far, would make quadratic
// to fix them all (see system.complete).
func (s Subst) erases(t Type) bool {
	raw, other := false, false
	t.Has(func(u Type) bool {
		if !u.IsParam() {
			return false
		}
		if a, ok := s[u.Param()]; ok && a.Raw {
			raw = true
			return false
		}
		other = true
		return true
	})
	if other || raw {
		return !other
	}
	for _, a := range s {
		if a.Raw {
			return true
		}
	}
	return false
}

// projected reports whether t is a parameter that s replaces by an out or
// in projection.
func (s Subst) projected(t Type) bool {
	if !t.IsParam() {
		return false
	}
	r, ok := s[t.Param()]
	return ok && (r.V == Out || r.V == In)
}

// declaredVar returns the declaration-site variance of class c's i-th type
// parameter.
func declaredVar(c *ClassSym, i int) Variance {
	c.Ensure()
	if i < len(c.TypeParams) {
		return c.TypeParams[i].Var
	}
	return Inv
}

// applyArg substitutes inside a type argument, of a type in position
// pos, whose variance with the declaration's is v. A projection that
// replaces an invariant occurrence becomes the argument's projection: T
// in Box<T> with T := out X gives Box<out X>. Inside an in argument the
// position is the opposite: the Res<E> of a Cont<in T> read as a
// Cont<Res<E>> is written to.
// In a type written to, as a parameter's, an out projection is a type
// only Nothing is a subtype of, as Kotlin's captured type is: nothing but
// Box<Nothing> can be passed for a Box<T> or a Box<out T> then.
func (s Subst) applyArgA(a Arg, pos, v Variance, mode substMode) (Arg, bool) {
	if a.V == Star {
		return a, false
	}
	if a.T.IsParam() {
		if r, ok := s[a.T.Param()]; ok {
			if a.V == Inv && v != Inv && pos == In && (r.V == Out || r.V == In) {
				// A capture in an argument of declared variance of a type
				// written to is approximated as a type: for C, the capture
				// of out Number, a parameter (C) -> Unit takes a
				// (Number) -> Unit, as a lambda sees it. Read, the
				// argument stays a projection.
				if v == In {
					pos = Out + In - pos
				}
				t, _ := s.applyA(a.T, pos, mode)
				return Arg{T: t}, true
			}
			switch {
			case r.V == Star && pos == Out && a.V != In:
				// Read through a star projection, the capture is within
				// the parameter's bound, as kotlinc approximates it:
				// through a Base<*> of Base<T : Base<T>>, a List<T> is a
				// List<out Base<*>>.
				if b, ok := s.starBound(a.T.Param()); ok {
					return Arg{V: Out, T: withFlags(b, a.T)}, r.V == Out || r.V == In
				}
				if p := a.T.Param(); a.T.D && len(p.Bounds) <= 1 {
					// T & Any is within the bound made not null.
					b := AnyType
					if len(p.Bounds) == 1 {
						b = p.Bounds[0].NonNull()
					}
					return Arg{V: Out, T: b}, true
				}
				if p := a.T.Param(); len(p.Bounds) > 1 {
					// Kotlin's is the intersection of its bounds, as
					// is the parameter itself: E of Exp<*> for an
					// Exp<E> where E : Enum<E>, E : Variant.
					return Arg{V: Out, T: a.T}, r.V == Out || r.V == In
				}
				return r, true
			case pos == In && r.V == In && a.V == In:
				// Written to, in of an in projection's capture is in its
				// parameter's bound: B<in CharSequence>.foo(x: A<in E>)
				// takes an A<in Any?>.
				if p := a.T.Param(); len(p.Bounds) == 0 {
					return Arg{V: In, T: withFlags(AnyType.Nullable(), a.T)}, true
				} else if len(p.Bounds) == 1 && !p.Bounds[0].HasParams() {
					return Arg{V: In, T: withFlags(p.Bounds[0], a.T)}, true
				}
				return Arg{V: a.V, T: withFlags(r.T, a.T)}, true
			case mode == substParam && pos == In && a.V == Inv && v == Inv && (r.V == Star || r.V == In):
				// Passed to a parameter, an invariant argument replaced by
				// a star or an in projection is Kotlin's captured type,
				// which no type but itself is: KC<*>.setW(w: Wrapper<E>)
				// and KC<in String>'s take no Wrapper<String>. As for an
				// out projection, only a Wrapper<Nothing> passes.
				return Arg{V: Out, T: withFlags(NothingType, a.T)}, true
			case r.V == Star:
				// Read, a star in an invariant argument is a capture
				// approximated, which makes the argument out: T of
				// B<*, *> for B<R, T : B<List<R>, T>> is B<out List<*>, *>.
				return r, pos == Out
			case a.V == Out && r.V == Inv && a.T.P && a.T.K == TypeParam && r.T.N && !r.T.P && r.T.K != Null && r.T.K != Nothing:
				// A Java method's JavaBox<? extends T> for a T of X?:
				// K2's T is (T & Any..T?) there, which X? makes X!, so
				// the result is a JavaBox<out X!>.
				return Arg{V: Out, T: r.T.Platform()}, false
			case r.V == Inv:
				return Arg{V: a.V, T: withFlags(r.T, a.T)}, r.V == Out || r.V == In
			case pos == In && r.V == Out && a.V != In:
				return Arg{V: Out, T: withFlags(NothingType, a.T)}, r.V == Out || r.V == In
			case a.V == Inv && r.V == Out && pos == Out && a.T.P && a.T.K == TypeParam && r.T.N && !r.T.P && r.T.K != Null && r.T.K != Nothing:
				// A Java class's L!, as of its supertype Bar<L>, read
				// through the capture of out X?: K2's Captured(out X?)!,
				// approximated as X!. A Java Foo<out Number?> is a
				// Bar<Number!>, not a Bar<Number?>.
				return Arg{V: Out, T: r.T.Platform()}, true
			case a.V == Inv || a.V == r.V:
				return Arg{V: r.V, T: withFlags(r.T, a.T)}, r.V == Out || r.V == In
			case pos == In:
				// Written to, an argument projected the other way than
				// its capture is within the projection's type: Optional<out
				// E>.map takes a Function<in E, …>.
				return Arg{V: a.V, T: withFlags(r.T, a.T)}, r.V == Out || r.V == In
			}
			return Arg{V: Star}, false
		}
		return a, false
	}
	if v == In {
		pos = Out + In - pos
	}
	t, approx := s.applyA(a.T, pos, mode)
	return Arg{V: a.V, T: t}, approx
}

// javaParam reports whether p is a type parameter of a Java class without
// bounds, whose bound is Any!.
func javaParam(p *TypeParamSym) bool {
	c, ok := p.Owner.(*ClassSym)
	return ok && len(p.Bounds) == 0 && c.External && c.KotlinName == "" && c.Java == nil && !c.FromKotlin
}

// javaOwned reports whether p is a type parameter of a Java class or of
// one of its methods.
// RawArgs returns raw type t with its parameters' erasures as its
// arguments, as K2 reads a raw type: a Java class's flexible, B<Any!> of
// B<T> and B<C!> of B<T extends C<?>>, and a Kotlin class's its declared
// bound, B<Any?> of B<T>, which a Java class's implements B makes raw.
func RawArgs(t Type) Type {
	args := make([]Arg, len(t.C.TypeParams))
	for i, tp := range t.C.TypeParams {
		b := tp.Bound()
		switch {
		case b.IsParam():
			b = AnyType
		case b.K == Class && !b.C.Array:
			b.A = nil
		}
		if javaOwned(tp) {
			b = b.Platform()
		}
		args[i] = Arg{T: b}
	}
	t.A = MakeArgs(args)
	return t
}

func javaOwned(p *TypeParamSym) bool {
	var c *ClassSym
	switch o := p.Owner.(type) {
	case *ClassSym:
		c = o
	case *FunSym:
		c = o.Owner
	}
	return c != nil && (c.External || c.Source) && c.KotlinName == "" && c.Java == nil && !c.FromKotlin
}

// jdkParam reports whether p is a type parameter of a JDK class or of
// one of its methods.
func jdkParam(p *TypeParamSym) bool {
	var c *ClassSym
	switch o := p.Owner.(type) {
	case *ClassSym:
		c = o
	case *FunSym:
		c = o.Owner
	}
	return c != nil && c.External && (strings.HasPrefix(c.Name, "java/") || strings.HasPrefix(c.Name, "javax/"))
}

// ParamCycle reports whether the bounds of p, followed through the type
// parameters they are, lead back to p.
func ParamCycle(p *TypeParamSym) bool {
	seen := map[*TypeParamSym]bool{}
	for q := p; len(q.Bounds) > 0 && q.Bounds[0].IsParam(); {
		q = q.Bounds[0].Param()
		if q == p {
			return true
		}
		if seen[q] {
			return false
		}
		seen[q] = true
	}
	return false
}

// recursiveStar reports whether p has a single class bound that p occurs in.
func recursiveStar(p *TypeParamSym) bool {
	return len(p.Bounds) == 1 && p.Bounds[0].K == Class && hasParam(p.Bounds[0], p)
}

// hasParam reports whether p occurs in t.
func hasParam(t Type, p *TypeParamSym) bool {
	if t.IsParam() {
		return t.Param() == p
	}
	if t.A != nil {
		for _, a := range t.A.List {
			if a.V != Star && hasParam(a.T, p) {
				return true
			}
		}
	}
	return false
}

// starBound returns the bound of type parameter p that a star projection
// for it stands for, if it is a class type: with stars for its class's
// type parameters, but for those s gives a type argument without a
// projection, which the bound takes, as K2's capture of the star is
// bounded: F of Impl<String, *>, for Impl<I, F : Foo<Out<I>>>, is a
// Foo<Out<String>>.
func (s Subst) starBound(p *TypeParamSym) (Type, bool) {
	if len(p.Bounds) != 1 || p.Bounds[0].K != Class {
		return Type{}, false
	}
	ps := map[*TypeParamSym]bool{p: true}
	var given Subst
	if c, ok := p.Owner.(*ClassSym); ok {
		for _, q := range c.TypeParams {
			if r, ok := s[q]; ok && q != p && r.V == Inv && !r.Raw && r.T.K != Invalid {
				if given == nil {
					given = Subst{}
				}
				given[q] = r
				continue
			}
			ps[q] = true
		}
	}
	b := starred(p.Bounds[0], ps)
	if given != nil {
		b = given.Apply(b)
	}
	return b, true
}

// starred replaces the arguments of t that are the type parameters ps by
// star projections.
func starred(t Type, ps map[*TypeParamSym]bool) Type {
	if t.K != Class || t.A == nil {
		return t
	}
	args := make([]Arg, t.A.Len())
	for i, a := range t.A.List {
		switch {
		case a.V == Star:
			args[i] = a
		case a.T.IsParam() && ps[a.T.Param()]:
			args[i] = Arg{V: Star}
		default:
			args[i] = Arg{V: a.V, T: starred(a.T, ps)}
		}
	}
	t.A = MakeArgs(args)
	return t
}

// withFlags applies the nullability written on a type parameter's
// occurrence (T?, T & Any, or a Java T!), and its DSL markers, to the
// type that replaces it.
func withFlags(r, occ Type) Type {
	if occ.M != 0 {
		r = r.WithMarkers(occ.Markers())
	}
	switch {
	case r.K == Invalid:
		return r
	case occ.N && !occ.P:
		if r.P && r.K == Class && r.C.ReadOnly != nil {
			// A Java collection, (Mutable)List<E>!, for a T?: kotlinc's
			// (Mutable)List<E>?, which a read-only List is too. Of kc's
			// types only the platform one is both.
			return r
		}
		return r.Nullable()
	case occ.P && occ.D && occ.K == TypeVar:
		// An inference variable's (T & Any .. T?): see check's
		// system.sub.
		if r.K == Nothing || r.K == Null {
			return NullType.Platform()
		}
		if r.P || r.K == Unit {
			return r
		}
		return r.NonNull().Platform()
	case occ.D:
		return r.NonNull()
	case occ.P:
		if r.K == Nothing {
			// Kotlin's Nothing!, of a Java T for a T inferred from null:
			// a platform Nothing?, which takes null and is a Nothing, but
			// returns, unlike Nothing: set(key, null) of a Java <T> T
			// set(String, T) isn't the end of the code.
			return NullType.Platform()
		}
		if r.N || r.K == Unit {
			return r
		}
		r.N, r.P, r.D = true, true, false
	}
	return r
}

// ApproxFlexNothing returns t, the type of a declaration or a
// variable's bound, with Kotlin's Nothing! (see withFlags) as the Nothing?
// it approximates to: val x = set(key, null) of a Java <T> T set(String,
// T) is a Nothing?, not a Nothing that a String takes.
func ApproxFlexNothing(t Type) Type {
	if t.K == Null && t.P {
		return NullType
	}
	return t
}

// TypeParamsString formats type parameters as in a declaration: <K, V>.
func TypeParamsString(ps []*TypeParamSym) string {
	if len(ps) == 0 {
		return ""
	}
	names := make([]string, len(ps))
	for i, p := range ps {
		names[i] = p.Name
	}
	return "<" + strings.Join(names, ", ") + ">"
}
