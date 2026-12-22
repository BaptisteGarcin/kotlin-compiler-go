package check

import (
	"fmt"
	"slices"
	"strings"

	"github.com/barteo/kotlin-compiler-go/internal/syntax"
	"github.com/barteo/kotlin-compiler-go/internal/types"
)

// Lambdas with receivers.
//
// A lambda whose expected type is a function type with a receiver, A.() ->
// R, has an implicit receiver: its first parameter, a local named
// $this$label, as kotlinc names it, whose members and extensions can be
// used unqualified, and which this means in its body. Nested lambdas
// capture it as any other parameter.
//
// An unqualified name is looked up in the lambdas' receivers, innermost
// first, after locals and before the enclosing class's members and
// top-level declarations. A name a receiver has is rewritten to a member
// access or call on it: f(x) becomes this.f(x), with this the receiver.

// receiverFor returns the implicit receiver this refers to: the innermost
// lambda's receiver, or with a label, the receiver of the innermost lambda
// with the label. It returns nil if this is the enclosing class's. In the
// supertypes of an object expression or a local class, the arguments of
// its superclass's constructor and its delegates, which the object isn't
// yet, this is the code around it's.
func (c *Checker) receiverFor(x *syntax.This) *implicitRecv {
	if x.Class {
		return nil
	}
	header := c.cls == nil && c.staticCls != nil && c.anon[c.staticCls] != nil
	sam := c.samThis()
	for i := len(c.recvs) - 1; i >= 0; i-- {
		r := &c.recvs[i]
		switch {
		case x.Recv != nil:
			if r.sym == x.Recv {
				return r
			}
		case x.Label == "" && r.outer && !header && !sam:
			return nil // the object's this
		case x.Label == "" || x.Label == r.label:
			return r
		}
	}
	if x.Recv != nil {
		// A context argument: a context parameter.
		for i := range c.ctxs {
			if r := &c.ctxs[i]; r.sym == x.Recv {
				return r
			}
		}
	}
	return nil
}

// samThis reports whether the code is that of the object a composable
// lambda converted to a fun interface is (see composableSAM), whose this
// is the code around it's.
func (c *Checker) samThis() bool {
	if c.cls == nil || !c.cls.Anonymous {
		return false
	}
	d, ok := c.cls.Decl.(*syntax.ClassDecl)
	return ok && d.SAM
}

// ownCls returns the class whose members the code names unqualified, as
// this's: c.cls, but none in the code of the object a composable lambda
// converted to a fun interface is (see samThis), whose body names the
// code around's, as the lambda's does: toString() there is the enclosing
// class's, and a top-level function of the method's name is that
// function, not the method.
func (c *Checker) ownCls() *types.ClassSym {
	if c.samThis() {
		return nil
	}
	return c.cls
}

// labelReceivers returns the number of receivers that label names, as
// kotlinc's implicit receivers by label: of declarations, an extension
// function's or a class's, and of lambdas with a receiver.
func (c *Checker) labelReceivers(label string) (decls, lambdas int) {
	if c.cls != nil && simpleName(c.cls) == label {
		decls++
		// Or an object around it of the same name, whose this the code
		// can name too: object A { object B { object A { this@A } } }.
		inner := c.cls.Inner
		for k := c.cls.Outer; k != nil; k = k.Outer {
			if simpleName(k) == label && (inner || k.Object) {
				decls++
				break
			}
			inner = inner && k.Inner
		}
	}
	for i := range c.recvs {
		if r := &c.recvs[i]; r.label == label {
			if _, lambda := r.owner.(*syntax.Lambda); lambda {
				lambdas++
			} else {
				decls++
			}
		}
	}
	return decls, lambdas
}

// ambiguousLabel reports whether label names the receivers of more than
// one declaration, as kotlinc's AMBIGUOUS_LABEL: an extension function's
// and a class's, or two extension functions'. Where all but one of them
// are lambdas', the innermost is meant, with labelClash's warning
// (ambiguityDiagnosticFor).
func (c *Checker) ambiguousLabel(label string) bool {
	decls, _ := c.labelReceivers(label)
	return decls > 1
}

// labelClash reports whether label names the receivers of more than one
// lambda, or of lambdas and one declaration, of which kotlinc warns
// (LABEL_NAME_CLASH) and takes the innermost.
func (c *Checker) labelClash(label string) bool {
	decls, lambdas := c.labelReceivers(label)
	return decls <= 1 && decls+lambdas > 1
}

// thisExpr checks this, or this@label.
func (c *Checker) thisExpr(x *syntax.This) types.Type {
	if x.Label != "" && !x.Class && x.Recv == nil && c.ambiguousLabel(x.Label) {
		c.errorf(x.P, "AMBIGUOUS_LABEL", "ambiguous label: %s", x.Label)
	} else if x.Label != "" && !x.Class && x.Recv == nil && c.labelClash(x.Label) {
		// this@block in lambdas of nested block { } calls, or in one
		// in fun block(): the innermost, of which kotlinc warns.
		p := x.P
		p.Col += len("this")
		c.warnf(p, "LABEL_NAME_CLASH", "there is more than one label with such a name in this scope")
	}
	if x.Obj != nil && x.Implicit {
		// An enclosing object a context argument is (see contextValue).
		return x.Obj.This()
	}
	r := c.receiverFor(x)
	if obj := c.headerThis(x, r); obj != nil {
		x.Obj = obj
		return obj.This()
	}
	if r != nil {
		if l, ok := r.owner.(*syntax.Lambda); ok {
			// As kotlinc, a this written in a lambda whose receiver's
			// type its call couldn't infer is reported too, as the
			// lambda is (see nestedRecvVar); an implicit one isn't.
			// Once the lambda is checked (see postponedLambda): an
			// error here would count against the call this is an
			// argument of.
			if u, ok := c.uninferredRecv[l]; ok && !x.Implicit && !slices.ContainsFunc(c.uninferredThis[l], func(e *syntax.Error) bool { return e.Pos == x.P }) {
				if c.uninferredThis == nil {
					c.uninferredThis = map[*syntax.Lambda][]*syntax.Error{}
				}
				e := &syntax.Error{File: c.file.Path, Pos: x.P, Name: "CANNOT_INFER_PARAMETER_TYPE",
					Msg: fmt.Sprintf("cannot infer type for type parameter '%s'. Specify it explicitly.", u.name)}
				if u.nested {
					e.Name, e.Msg = "CANNOT_INFER_RECEIVER_PARAMETER_TYPE", "cannot infer type for receiver parameter. Specify it explicitly."
				}
				c.uninferredThis[l] = append(c.uninferredThis[l], e)
			}
			if isPlaceholder(r.sym.Type) && !x.Implicit {
				// foo<unresolved.() -> Float> { this }: K2's receiver of
				// the placeholder's type it can't infer (kt49438.kt).
				c.errorf(x.P, "CANNOT_INFER_RECEIVER_PARAMETER_TYPE", "cannot infer type for receiver parameter. Specify it explicitly.")
			}
		}
		x.Recv = r.sym
		if r.sym != c.noCapture {
			c.capture(r.sym, r.depth)
		}
		t := c.scope.narrowed(r.sym)
		x.Cast = needsCast(r.sym.Type, t)
		return t
	}
	if c.cls == nil {
		if k := c.staticCls; x.Label != "" && k != nil && !k.Object && x.Label == k.DisplayName()[strings.LastIndexByte(k.DisplayName(), '.')+1:] {
			// this@A in A's header.
			c.errorf(x.P, "INSTANCE_ACCESS_BEFORE_SUPER_CALL", "'this' is not defined in this context")
			return types.InvalidType
		}
		if x.Label != "" {
			c.errorf(x.P, "UNRESOLVED_LABEL", "unresolved label: %s", x.Label)
			return types.InvalidType
		}
		if c.staticCls == nil {
			// Outside any class: a top-level declaration's, or an
			// extension property's initializer or delegate.
			c.errorf(x.P, "NO_THIS", "'this' is not defined in this context")
			return types.InvalidType
		}
		c.errorf(x.P, "INSTANCE_ACCESS_BEFORE_SUPER_CALL", "'this' is not defined in this context")
		return types.InvalidType
	}
	if name := c.cls.DisplayName(); x.Label != "" && x.Label != name[strings.LastIndexByte(name, '.')+1:] {
		// this@Outer of an outer class that a nested class cuts off: as
		// kotlinc, it is that class's instance, which can't be had here.
		for _, o := range c.inaccessibleOuters() {
			if n := o.DisplayName(); x.Label == n[strings.LastIndexByte(n, '.')+1:] {
				c.errorf(x.P, "INACCESSIBLE_OUTER_CLASS_RECEIVER", "outer class '%s' of non-inner class cannot be used as receiver", n)
				return o.This()
			}
		}
		if k := c.headerCls(); k != nil && !k.Object && x.Label == simpleName(k) {
			// this@A in an object expression in A's header, as K2.
			c.errorf(x.P, "INSTANCE_ACCESS_BEFORE_SUPER_CALL", "'this' is not defined in this context")
			return types.InvalidType
		}
		c.errorf(x.P, "UNRESOLVED_LABEL", "unresolved label: %s", x.Label)
		return types.InvalidType
	}
	if x.Label == "" && !x.Class && c.samThis() {
		// A composable SAM lambda's this, where the code around it has
		// none.
		c.errorf(x.P, "NO_THIS", "'this' is not defined in this context")
		return types.InvalidType
	}
	c.captureThis()
	t := c.cls.This()
	if n, ok := c.narrowedThis(); ok {
		x.Cast = needsCast(t, n)
		t = n
	}
	return t
}

// headerThis returns the object this refers to in a class's header, the
// arguments of its superclass's constructor and its delegates, where the
// class's instance isn't one yet: as in kotlinc, its own and its
// superclasses' companions come first, before the receivers of the code
// around (but not of lambdas in the header, r), then the objects in the
// static scope around (see scopeObjects). It returns nil if this is
// another's.
func (c *Checker) headerThis(x *syntax.This, r *implicitRecv) *types.ClassSym {
	if x.Label != "" || x.Recv != nil || x.Class || c.cls != nil || c.staticCls == nil {
		return nil
	}
	outside := 0 // the receivers of the code around
	if ctx := c.anon[c.staticCls]; ctx != nil {
		outside = len(ctx.recvs)
	}
	if r != nil {
		for i := range c.recvs {
			if &c.recvs[i] == r && i >= outside {
				return nil // a lambda's in the header
			}
		}
	}
	for k := c.staticCls; k != nil; k = k.Super {
		if k.Ensure(); k.Companion != nil {
			return k.Companion
		}
	}
	if r != nil || c.anon[c.staticCls] != nil {
		return nil
	}
	// Then the objects in the static scope around: the enclosing
	// classes' companions, their superclasses', and enclosing objects.
	// An object's own instance doesn't exist yet, so this is an outer
	// object's if there is one.
	objs := c.scopeObjects()
	for _, obj := range objs {
		if obj != c.staticCls {
			return obj
		}
	}
	if len(objs) > 0 {
		return objs[0]
	}
	return nil
}

// recvThis returns this, referring to an implicit receiver.
func recvThis(r *implicitRecv, p syntax.Pos) *syntax.This {
	this := &syntax.This{Recv: r.sym, Implicit: true}
	this.P = p
	return this
}

// recvMember checks a name that isn't a local as a property of an implicit
// receiver: x is this.x for the innermost receiver that has a property x.
// It reports false if none has.
func (c *Checker) recvMember(x *syntax.Ident) (types.Type, bool) {
	for i := len(c.recvs) - 1; i >= 0; i-- {
		if c.recvs[i].outer && (c.ownCls() != nil && c.ownProp(x) || c.headerStaticProp(x.Name)) {
			return types.InvalidType, false // the object's own
		}
		r := &c.recvs[i]
		m := &syntax.Member{X: recvThis(r, x.P), Name: x.Name}
		m.P = x.P
		n := len(c.errs)
		// The receiver is captured only if it has the property.
		saved := c.noCapture
		c.noCapture = r.sym
		t := c.expr(m, noWant)
		c.noCapture = saved
		// A property private to this is still the receiver's, as in K2,
		// and its use an error.
		// So is one whose type is a recursive problem here, y of
		// private val y = object { val a = y }.
		if len(c.errs) > n && !(len(c.errs) == n+1 && m.Prop != nil && m.Prop.PrivateToThis && strings.Contains(c.errs[n].Msg, privateToThisMsg)) &&
			!(m.Prop != nil && c.inferenceErrs(c.errs[n:], x.P)) && !(m.Getter != nil && allAmbiguous(c.errs[n:])) {
			c.errs = c.errs[:n]
			continue
		}
		c.capture(r.sym, r.depth)
		x.Member = m
		return t, true
	}
	return types.InvalidType, false
}

// allAmbiguous reports whether errs are all overload resolution
// ambiguities: an implicit receiver's extension properties, which take it
// but none more specifically, are still its, as { TODO() }'s in
// with({ TODO() }) { p } of (() -> String).p and (() -> Unit).p.
func allAmbiguous(errs []*syntax.Error) bool {
	for _, e := range errs {
		if e.Name != "OVERLOAD_RESOLUTION_AMBIGUITY" {
			return false
		}
	}
	return true
}

// inferenceErrs reports whether errs, of reading a property at p, are
// all errors of a type checking that ran into a recursive problem, or
// those of the inference of another declaration's type the read ran,
// elsewhere than at p: a.x of val b = a.x in a's object, read in b's
// inference, whose recursive a K2 finds no x of.
func (c *Checker) inferenceErrs(errs []*syntax.Error, p syntax.Pos) bool {
	for _, e := range errs {
		if !strings.HasPrefix(e.Msg, "type checking has run into a recursive problem") && e.File == c.file.Path && e.Pos == p {
			return false
		}
	}
	return true
}

// headerStaticProp reports whether, in a class's header, such as its
// call of its superclass's constructor, a property named name is in the
// class's static scope: its companion's, or a superclass's companion's,
// which come before an outer class's this, as in kotlinc.
func (c *Checker) headerStaticProp(name string) bool {
	if c.cls != nil || c.staticCls == nil {
		return false
	}
	for k := c.staticCls; k != nil; k = k.Super {
		k.Ensure()
		if obj := k.Companion; obj != nil && !obj.External && c.userProp(obj, name) != nil {
			return true
		}
	}
	return false
}

// recvTarget returns the target of an assignment: a name that isn't a
// local but a property of an implicit receiver is that property.
func (c *Checker) recvTarget(x syntax.Expr) syntax.Expr {
	id, ok := x.(*syntax.Ident)
	if !ok || len(c.recvs) == 0 {
		return x
	}
	if v, _, local := c.scope.lookup(id.Name); local && propParam(v) == nil {
		return x
	}
	n := len(c.errs)
	if _, ok := c.recvMember(id); ok && id.Member != nil && (id.Member.Prop != nil || id.Member.Getter != nil) {
		c.errs = c.errs[:n] // the assignment checks the target again
		return id.Member
	}
	id.Member = nil
	return x
}

// propParam returns the property that a primary constructor parameter
// declares, val x or var x, and nil for other variables. In property
// initializers and init blocks, as in Kotlin, its name is the property's
// for implicit receivers, whose members come first, and for assignments.
func propParam(v *types.VarSym) *types.VarSym {
	if v == nil || v.Kind != types.Param {
		return nil
	}
	if cp, ok := v.Decl.(*syntax.CtorParam); ok && cp.IsProp {
		return cp.PropSym
	}
	return nil
}

// recvCall rewrites an unqualified call f(args) to a call on the innermost
// implicit receiver that has a function f that takes the arguments: a
// member or an extension. It reports false if none has.
//
// As in Kotlin, a receiver whose members can't take the arguments' types
// gives way to an outer one that has the function: raise("") in
// with(a) { with(b) { raise("") } } for a Thrower<String> and a
// Thrower<Double> is a's raise(String). Without one, it is the inner
// receiver's call, an error.
func (c *Checker) recvCall(x *syntax.Call, id *syntax.Ident) bool {
	var inner *syntax.Member
	var ts []types.Type
	refFun := c.refPastVar(id.Name, x)
	for i := len(c.recvs) - 1; i >= 0; i-- {
		r := &c.recvs[i]
		if r.outer && c.ownCls() != nil && (c.hasFun(c.cls.This(), id.Name, x) || c.ownStaticTakes(id.Name, x)) {
			// The object's own, or a static method of its Java
			// superclass: foo() in an inner class B : A() is A.foo(),
			// not the outer class's foo(). Unless only its members have
			// the name and none takes the arguments' types, and the
			// outer class's do, as each level of scope in Kotlin:
			// check(path, config) in an inner class with a
			// check(path, excludes) is the outer class's.
			if c.ownStaticTakes(id.Name, x) || !c.onlyMembers(c.cls.This(), id.Name, x) || !c.memberFun(c.scope.narrowed(r.sym), id.Name, x) {
				return false
			}
			if ts == nil {
				ts = c.argTypes(x)
			}
			if c.membersTake(c.cls.This(), id.Name, x, ts) || !c.membersTake(c.scope.narrowed(r.sym), id.Name, x, ts) {
				return false
			}
		}
		m := &syntax.Member{X: recvThis(r, id.P), Name: id.Name}
		m.P = id.P
		t := c.scope.narrowed(r.sym)
		if !c.hasFun(t, id.Name, x) && (refFun || !c.hasFunProp(t, id.Name, x) && !c.extPropInvoked(m, t, c.classOf(t), x)) {
			continue
		}
		if c.protectedOnly(t, id.Name, x) && c.outerRecvHasFun(i, id.Name, x) {
			// Only its protected members, which the code can't call on
			// it, are of the name: kb() in K<Int>.use() of a KSub : K<String>
			// is this@KSub's, not the extension receiver's.
			continue
		}
		if r.sym.Kind == types.Param && !c.hasFun(t, id.Name, x) && !c.extPropInvoked(m, t, c.classOf(t), x) && c.nullableFunProp(t, id.Name) {
			// A lambda's receiver's property of a nullable function type,
			// which can't be invoked, gives way to the scopes outside as
			// in K2: fn() in run { } in a class is the class's fn, with
			// its smart cast (see outerInvokeValue).
			continue
		}
		if i > 0 && !c.explicitRecvFits(t, id.Name, x) {
			// function<A>() for fun <T> T.function() is an outer A
			// receiver's, not an inner B's.
			if inner == nil {
				inner = m
			}
			continue
		}
		if inner == nil && i > 0 && c.onlyMembers(t, id.Name, x) {
			if ts == nil {
				ts = c.argTypes(x)
			}
			if !c.membersTake(t, id.Name, x, ts) {
				inner = m
				continue
			}
		}
		if inner == nil && i > 0 && !c.memberFun(t, id.Name, x) && !c.hasFunProp(t, id.Name, x) {
			if ts == nil {
				ts = c.argTypes(x)
			}
			if !c.extensionsTake(t, id.Name, x, ts) {
				// Its extensions can't take the arguments either, with
				// the type arguments its type fixes: yield2(1) for
				// RestrictedController<T>.yield2(x: T) in a
				// RestrictedController<String>'s lambda in an
				// RestrictedController<Int>'s is the outer one's.
				inner = m
				continue
			}
		}
		if c.extensionsGiveWayToClass(t, id.Name, x) || c.wrongRecvExtsGiveWay(t, id.Name, x) {
			continue
		}
		if !c.extensionsGiveWay(t, id.Name, x) {
			c.poisonedRecv(r, t, x, id)
			c.rewriteFun(x, m)
			return true
		}
	}
	if inner != nil {
		c.rewriteFun(x, inner)
		return true
	}
	return false
}

// protectedOnly reports whether the functions named name that an
// implicit receiver of type t has for call x are all protected members
// the code can't call on it, by the rule of protectedVia: an extension
// receiver of the protected member's class, not of the subclass the code
// is in, and no extension of the name takes it.
func (c *Checker) protectedOnly(t types.Type, name string, x *syntax.Call) bool {
	cls := c.classOf(t.NonNull())
	if cls == nil || c.file != nil && c.file.SuppressInvisible {
		return false
	}
	var ms []*types.FunSym
	for _, f := range c.javaMethods(cls, name) {
		if c.mayTake(f, x) {
			ms = append(ms, f)
		}
	}
	if len(ms) == 0 {
		return false
	}
	for _, cl := range c.extCalleesFor(name, t.Flex(), x) {
		if c.mayTake(cl.f, x) {
			return false
		}
	}
	for _, f := range ms {
		o := f.Owner
		if !protectedFun(f) || o.CompanionOf != nil || o.Object || c.javaPackage(o) || c.protectedViaClass(o, f, cls, nil) {
			return false
		}
	}
	return true
}

// outerRecvHasFun reports whether an implicit receiver outside the i'th,
// or the class's this, has a function named name that may take call x.
func (c *Checker) outerRecvHasFun(i int, name string, x *syntax.Call) bool {
	for j := i - 1; j >= 0; j-- {
		if c.hasFun(c.scope.narrowed(c.recvs[j].sym), name, x) {
			return true
		}
	}
	return c.ownCls() != nil && c.hasFun(c.cls.This(), name, x)
}

// namedRecvCall rewrites an unqualified call f(args) that no function
// takes to a call on the innermost implicit receiver with a function f,
// whatever its parameters: as K2 ranks a candidate that fails by its
// arguments above one whose receiver doesn't fit, fn("") in
// "".apply { } for an A.fn(b: Int) in an extension of A is A's fn, an
// argument's mismatch. It reports false if no receiver has one.
func (c *Checker) namedRecvCall(x *syntax.Call, id *syntax.Ident) bool {
	for i := len(c.recvs) - 1; i >= 0; i-- {
		r := &c.recvs[i]
		if c.hasNamedFun(c.scope.narrowed(r.sym), id.Name) {
			m := &syntax.Member{X: recvThis(r, id.P), Name: id.Name}
			m.P = id.P
			c.rewriteFun(x, m)
			return true
		}
	}
	return false
}

// explicitRecvFits reports whether a receiver of type t may take call x
// with explicit type arguments: false only if all the functions it may
// take are extensions whose receiver's type, with those arguments,
// isn't t's.
func (c *Checker) explicitRecvFits(t types.Type, name string, x *syntax.Call) bool {
	if len(x.TypeArgs) == 0 || c.memberFun(t, name, x) || c.hasFunProp(t, name, x) {
		return true
	}
	var args []types.Type
	n := len(c.errs)
	defer func() { c.errs = c.errs[:n] }()
	for _, a := range x.TypeArgs {
		if a.Variance == types.Star || a.Type == nil {
			return true
		}
		at := c.resolveType(a.Type)
		if at.K == types.Invalid {
			return true
		}
		args = append(args, at)
	}
	found := false
	for _, cl := range c.extCalleesFor(name, t.Flex(), x) {
		f := cl.f
		if !c.mayTake(f, x) {
			continue
		}
		found = true
		if len(f.TypeParams) != len(args) {
			return true
		}
		sub := types.Subst{}
		for i, p := range f.TypeParams {
			sub[p] = types.Arg{T: args[i]}
		}
		if c.subtype(t, sub.ApplyIn(f.Recv)) {
			return true
		}
	}
	return !found
}

// onlyMembers reports whether the functions that a receiver of type t has
// that may take call x are all members: no extension or property of a
// function type.
func (c *Checker) onlyMembers(t types.Type, name string, x *syntax.Call) bool {
	if !c.memberFun(t, name, x) || c.hasFunProp(t, name, x) {
		return false
	}
	for _, cl := range c.extCalleesFor(name, t.Flex(), x) {
		if c.mayTake(cl.f, x) {
			return false
		}
	}
	return true
}

// membersTake reports whether a member function of a receiver of type t
// may take call x's arguments of types ts, as argTypes returns them, with
// the parameter types seen through t: Thrower<Double>'s raise(r: F) takes
// a Double.
func (c *Checker) membersTake(t types.Type, name string, x *syntax.Call, ts []types.Type) bool {
	cls := c.classOf(t.Flex())
	if cls == nil || types.MayBeNull(t.Flex()) {
		return true
	}
	fs := c.accessible(cls, c.javaMethods(cls, name))
	if len(fs) == 0 {
		return true // a built-in, or an inner class's constructor
	}
	for _, f := range fs {
		amap, ok := mapArgs(f, x)
		if !ok || f.Unsupported || !c.mayTake(f, x) {
			continue
		}
		cl := callee{f: f, amap: amap, names: x.Names}
		sub := c.memberSubst(t.Flex(), f.Owner)
		fits := true
		for i, at := range ts {
			p := sub.Apply(cl.argType(i, x.Args))
			if at.K == types.Invalid || p.K == types.Invalid || p.HasParams() || p.HasVars() || at.HasVars() {
				continue
			}
			if lit, ok := x.Args[i].(*syntax.IntLit); ok && fitsLit(lit, p) {
				continue
			}
			if _, sam := c.samValue(at, p); !sam && !c.subtype(at, p) {
				fits = false
				break
			}
		}
		if fits {
			return true
		}
	}
	return false
}

// extensionsTake reports whether an extension function named name of a
// receiver of type t may take call x's arguments of types ts, as argTypes
// returns them, with the type parameters the receiver's type fixes
// replaced: T of fun <T> C<T>.f(x: T) is String for a C<String>, which
// an invariant type argument of the receiver's class fixes; of fun <T>
// T.f(x: T) nothing is, as T may be a supertype of t.
func (c *Checker) extensionsTake(t types.Type, name string, x *syntax.Call, ts []types.Type) bool {
	if types.MayBeNull(t.Flex()) {
		return true
	}
	var fs []*types.FunSym
	for _, cl := range c.extCalleesFor(name, t.Flex(), x) {
		if !c.mayTake(cl.f, x) {
			continue
		}
		f := cl.f
		if sub := c.fixedRecvTypeArgs(f, t.Flex()); len(sub) > 0 {
			cp := *f
			cp.Params = make([]*types.VarSym, len(f.Params))
			for i, p := range f.Params {
				v := *p
				v.Type = sub.Apply(p.Type)
				cp.Params[i] = &v
			}
			f = &cp
		}
		fs = append(fs, f)
	}
	return len(fs) == 0 || c.takeTypes(fs, x, ts)
}

// fixedRecvTypeArgs returns the type parameters of extension f that a
// receiver of type rt fixes: those that are invariant type arguments of
// f's receiver's class, where rt's class's supertype has an invariant
// type argument.
func (c *Checker) fixedRecvTypeArgs(f *types.FunSym, rt types.Type) types.Subst {
	recv := f.Recv
	if !f.Ext || recv.K != types.Class || recv.A == nil || rt.K == types.Invalid {
		return nil
	}
	sup, ok := c.asSuper(rt.NonNull(), recv.C)
	if !ok || sup.A == nil || sup.A.Len() != recv.A.Len() {
		return nil
	}
	recv.C.Ensure()
	sub := types.Subst{}
	for i := range recv.A.Len() {
		a, b := recv.A.Get(i), sup.A.Get(i)
		if a.T.K != types.TypeParam || !slices.Contains(f.TypeParams, a.T.Param()) || a.V != types.Inv || b.V != types.Inv || b.T.K == types.Invalid || b.T.HasVars() {
			continue
		}
		if i >= len(recv.C.TypeParams) || recv.C.TypeParams[i].Var != types.Inv {
			continue
		}
		if _, dup := sub[a.T.Param()]; dup {
			return nil
		}
		sub[a.T.Param()] = b
	}
	return sub
}

// extensionsGiveWay reports whether a lambda receiver of type t, whose
// only functions that may take a call are extensions, gives way to a
// top-level function: as thisExtension does for the class's this, a call
// with a lambda is checked once, so the arguments' types decide. In
// embeddedServer { log(TAG, INFO) { } }, Application's Any.log(priority,
// metaData, message) gives way to log(tag: String, priority, ...).
func (c *Checker) extensionsGiveWay(t types.Type, name string, x *syntax.Call) bool {
	if !hasLambda(x.Args) || c.memberFun(t, name, x) || c.hasFunProp(t, name, x) || !c.anyMayTake(c.topFuns(name), x) {
		return false
	}
	var fs []*types.FunSym
	for _, cl := range c.extCalleesFor(name, t.Flex(), x) {
		if c.mayTake(cl.f, x) {
			fs = append(fs, cl.f)
		}
	}
	return len(fs) > 0 && !c.takeTypes(fs, x, c.argTypes(x))
}

// wrongRecvExtsGiveWay reports whether an implicit receiver of type t,
// whose only functions that may take call x are generic extensions that
// can't take it whatever their type arguments (see recvContradicts and
// recvOutOf),
// gives way to a top-level function that may take the call: K2 drops a
// candidate whose receiver doesn't fit its bounds and moves on, so use(f)
// in with(list) { } is a top-level use(p: Any?), not the standard
// library's use of a Closeable.
func (c *Checker) wrongRecvExtsGiveWay(t types.Type, name string, x *syntax.Call) bool {
	if c.memberFun(t, name, x) || c.hasFunProp(t, name, x) || !c.anyMayTake(c.topFuns(name), x) {
		return false
	}
	var fs []*types.FunSym
	for _, cl := range c.extCalleesFor(name, t.Flex(), x) {
		if c.mayTake(cl.f, x) {
			fs = append(fs, cl.f)
		}
	}
	return len(fs) > 0 && c.recvsDontFit(fs, t, x)
}

// recvsDontFit reports whether none of generic extensions fs can take a
// receiver of type t for call x, whatever their type arguments (see
// recvContradicts and recvOutOf).
func (c *Checker) recvsDontFit(fs []*types.FunSym, t types.Type, x *syntax.Call) bool {
	for _, f := range fs {
		if bad, _ := c.recvContradicts(f, t.Flex(), x.Fun.Pos()); !bad && !c.recvOutOf(f, t.Flex(), x.Fun.Pos()) {
			return false
		}
	}
	return true
}

// extensionsGiveWayToClass reports whether a receiver of type t, whose
// only functions that may take a call are extensions, gives way to the
// class's members: as K2 moves on from inapplicable candidates, apply(r)
// in launch { } is the class's apply(result: R), not the standard
// library's apply on the lambda's CoroutineScope, which takes a block.
func (c *Checker) extensionsGiveWayToClass(t types.Type, name string, x *syntax.Call) bool {
	if c.ownCls() == nil || c.memberFun(t, name, x) || c.hasFunProp(t, name, x) || !c.memberFun(c.cls.This(), name, x) {
		return false
	}
	var fs []*types.FunSym
	for _, cl := range c.extCalleesFor(name, t.Flex(), x) {
		if !c.mayTake(cl.f, x) {
			continue
		}
		f := cl.f
		if sub, ok := c.recvTypeArgs(f, t.Flex()); ok && len(sub) > 0 {
			// Its type parameters as the receiver gives them: apply's
			// block is a CoroutineScope.() -> Unit there.
			cp := *f
			cp.Params = make([]*types.VarSym, len(f.Params))
			for i, p := range f.Params {
				v := *p
				v.Type = sub.Apply(p.Type)
				cp.Params[i] = &v
			}
			f = &cp
		}
		fs = append(fs, f)
	}
	ts := c.argTypes(x)
	return len(fs) > 0 && !c.takeTypes(fs, x, ts) && c.membersTake(c.cls.This(), name, x, ts)
}

// rewriteFun makes m call x's function.
func (c *Checker) rewriteFun(x *syntax.Call, m syntax.Expr) {
	c.rewrite(&x.Fun, m)
}

// rewrite replaces the expression *p of the tree with e.
func (c *Checker) rewrite(p *syntax.Expr, e syntax.Expr) {
	*p = e
}

// hasFun reports whether a receiver of type t has a member or extension
// function with a name that may take a call's arguments, judging by their
// number and names, and whether lambdas go to function-typed parameters.
func (c *Checker) hasFun(t types.Type, name string, x *syntax.Call) bool {
	if c.memberFun(t, name, x) {
		return true
	}
	for _, cl := range c.extCalleesFor(name, t.Flex(), x) {
		// One whose receiver type doesn't take t isn't, for the extension
		// property invoked instead: { "" }.f() of a fun (() -> Unit).f()
		// and a val (() -> String).f: () -> Int.
		if c.mayTake(cl.f, x) && (cl.f.Recv.K == types.Invalid || c.recvTakes(t.Flex(), cl.f.Recv)) {
			return true
		}
	}
	return false
}

// memberFun is hasFun without extensions: a member, built-in or inner
// class constructor that may take the call.
// innerMemberTakes reports whether the receiver of a lambda nested in the
// scope at depth, which declares a variable, has a member function name
// that may take call x.
func (c *Checker) innerMemberTakes(name string, x *syntax.Call, depth int) bool {
	for i := len(c.recvs) - 1; i >= 0; i-- {
		r := &c.recvs[i]
		if r.outer || r.depth <= depth {
			continue
		}
		if c.memberFun(c.scope.narrowed(r.sym), name, x) {
			return true
		}
	}
	return false
}

func (c *Checker) memberFun(t types.Type, name string, x *syntax.Call) bool {
	t = t.Flex()
	if t.IsIntersection() {
		// A member of any of its components: foo() on a this smart cast
		// to B & A is A's.
		for _, b := range t.Param().Bounds {
			if c.memberFun(b, name, x) {
				return true
			}
		}
		return false
	}
	fits := func(fs []*types.FunSym) bool {
		for _, f := range fs {
			if c.mayTake(f, x) {
				return true
			}
		}
		return false
	}
	if types.MayBeNull(t) && name == "toString" && len(x.Args) == 0 {
		return true // Any?.toString(), a built-in extension
	}
	if !types.MayBeNull(t) {
		if builtinFun(t, name, len(x.Args)) {
			return true
		}
		if anyMember[name] && len(x.Args) == map[bool]int{true: 1}[name == "equals"] && (t == types.StringType || t.IsNumeric() || t == types.CharType || t == types.BoolType) {
			return true // Any's, of a built-in type: "".hashCode()
		}
		if t == types.StringType && name == "subSequence" && len(x.Args) == 2 && x.Names == nil {
			// String's member subSequence(startIndex, endIndex), which the
			// explicit receiver's call takes too, also without the
			// standard library's deprecated extension.
			return true
		}
		if cls := c.classOf(t); cls != nil {
			cls.Ensure()
			if !cls.Missing && fits(c.accessible(cls, c.javaMethods(cls, name))) {
				return true
			}
			if n, _ := c.innerNamed(cls, name); n != nil {
				// An inner class's constructor: Inner() is this.Inner().
				n.Ensure()
				if fits(userCtors(n)) {
					return true
				}
			}
		}
	}
	return false
}

// providesDelegate reports whether a delegate of type t has a
// provideDelegate operator that call may call: hasFun's, but an
// extension's receiver must be within its type parameter's bound, as
// P.provideDelegate for P : MyClass isn't a String's.
//
// As K2, a provideDelegate that isn't an operator isn't one: the delegate
// is the value itself, without an error. An extension property of the
// name whose value the call may invoke is, as K2's NOT_FUNCTION_AS_OPERATOR.
func (c *Checker) providesDelegate(t types.Type, call *syntax.Call) bool {
	if m, ok := call.Fun.(*syntax.Member); ok && c.opProperty(m.X, t, "provideDelegate", call.Args...) {
		return true
	}
	if !c.hasFun(t, "provideDelegate", call) {
		return false
	}
	if cls := c.classOf(t.Flex()); cls != nil && !types.MayBeNull(t.Flex()) {
		cls.Ensure()
		if slices.ContainsFunc(c.javaMethods(cls, "provideDelegate"), conventionOperator) {
			return true
		}
	}
	for _, cl := range c.extCalleesFor("provideDelegate", t.Flex(), call) {
		if conventionOperator(cl.f) && c.recvTakes(t.Flex(), cl.f.Recv) && c.mayTake(cl.f, call) {
			return true
		}
	}
	return false
}

// hasFunProp reports whether a receiver of type t has a property with a
// name, which f(x) invokes: a property of function type, as
// transformAll(it) in a lambda in an extension of clikt's
// OptionWithValues, or of a class with an invoke operator, as fixture()
// in kotlinfixture's factory { }, Generator's fixture.invoke().
// nullableFunProp reports whether a receiver of type t has a property
// named name, of the program, whose function type may be null.
func (c *Checker) nullableFunProp(t types.Type, name string) bool {
	cls := c.classOf(t.Flex())
	if cls == nil || cls.External {
		return false
	}
	p := c.userProp(cls, name)
	if p == nil {
		return false
	}
	ensureVar(p)
	return p.Type.IsFunc() && types.MayBeNull(p.Type) && !p.Type.P
}

func (c *Checker) hasFunProp(t types.Type, name string, x *syntax.Call) bool {
	t = t.Flex()
	if types.MayBeNull(t) {
		return false
	}
	cls := c.classOf(t)
	if cls == nil {
		return false
	}
	if cls.External {
		// A library's: transformEach(ctx, values) in an object
		// expression in an extension of clikt's OptionWithValues.
		if len(c.javaMethods(cls, name)) > 0 || !c.hasProp(cls, name) {
			return false
		}
		m := &syntax.Member{Name: name}
		pt, ok := c.javaProperty(m, t)
		return ok && c.invokableWith(pt, x)
	}
	p := c.userProp(cls, name)
	if p == nil {
		return false
	}
	ensureVar(p)
	return c.invokableWith(p.Type, x)
}

// invokableWith reports whether a value of type t may be invoked with a
// call's arguments: it is of function type and they fit, or its class
// has an invoke function that may take them.
func (c *Checker) invokableWith(t types.Type, x *syntax.Call) bool {
	if t.Flex().IsFunc() {
		return c.invokeFitsType(t, x)
	}
	return c.hasFun(t, "invoke", x)
}

// onReceiver checks a call f(args) that recvCall or the caller rewrote to
// one on an implicit receiver, x.Fun. In Kotlin each level of scope is
// tried in turn, so a receiver's function that the arguments don't fit
// gives way to a top-level one: run(listOf("a")) in a class calls the
// package's run(List<String>), not the standard library's T.run(block),
// which mayTake can't tell from the call. When a top-level function may
// take the arguments too, and there are no lambdas, which are checked
// once, the call is checked first on its own, without the sink, which
// would defer its errors, as in append(run(listOf("a"))). If it has
// errors, it goes back to f(args) (id), and onReceiver reports false.
func (c *Checker) onReceiver(x *syntax.Call, id *syntax.Ident, want types.Type, sink *system) (types.Type, bool) {
	if hasLambda(x.Args) || !c.anyMayTake(c.topFuns(id.Name), x) && !c.anyMayTake(c.kotlinFuns(id.Name, false), x) {
		return c.call(x, want, sink), true
	}
	n := len(c.errs)
	c.call(x, want, nil)
	if len(c.errs) > n {
		c.errs = c.errs[:n]
		x.Fun = id
		return types.InvalidType, false
	}
	return c.call(x, want, sink), true
}

// thisExtension reports whether the enclosing class's this has an
// extension function with a name that may take a call's arguments.
func (c *Checker) thisExtension(name string, x *syntax.Call) bool {
	t := c.cls.This()
	if n, ok := c.narrowedThis(); ok {
		t = n
	}
	var fs []*types.FunSym
	for _, cl := range c.extCalleesFor(name, t, x) {
		if c.mayTake(cl.f, x) {
			fs = append(fs, cl.f)
		}
	}
	if len(fs) > 0 && c.recvsDontFit(fs, t, x) && c.anyMayTake(c.topFuns(name), x) {
		// Generic extensions that can't take this, the standard
		// library's use of a Closeable, give way to a top-level function.
		return false
	}
	if len(fs) == 0 || !hasLambda(x.Args) {
		return len(fs) > 0
	}
	// A call with a lambda is checked once, so onReceiver can't try the
	// extension and fall back: the arguments' types decide, those of
	// properties too, which mayTake doesn't know. Any.log(priority,
	// message) gives way to the top-level log(tag: String, priority,
	// message) in log(TAG, INFO) { }.
	return c.takeTypes(fs, x, c.argTypes(x))
}

// lowPriorityGivesWay drops the members marked
// @LowPriorityInOverloadResolution when an extension of rt that isn't
// hidden may take the call's arguments: kotlinc picks them only if nothing
// else fits, so SelectBuilder's deprecated member onTimeout(timeMillis,
// block) calls the extension SelectBuilder.onTimeout, not itself.
func (c *Checker) lowPriorityGivesWay(ms []*types.FunSym, name string, rt types.Type, x *syntax.Call) []*types.FunSym {
	if !slices.ContainsFunc(ms, func(f *types.FunSym) bool { return f.LowPriority }) ||
		!slices.ContainsFunc(c.extCalleesFor(name, rt, x), func(cl callee) bool { return !cl.f.Hidden && c.mayTake(cl.f, x) }) {
		return ms
	}
	return slices.DeleteFunc(slices.Clone(ms), func(f *types.FunSym) bool { return f.LowPriority })
}

// mayTake reports whether f may take a call's arguments: their number and
// names fit its parameters, lambdas go to function-typed ones, and
// arguments whose types are known before the call is checked (this,
// locals, literals) fit parameters that aren't generic. An implicit
// receiver whose functions don't take the arguments gives way to the
// next one, as emit(this) in buildCodeString { } calls the enclosing
// class's emit(CodeWriter), not CodeWriter.emit(String). So does one
// whose function has a context parameter that no implicit value fits.
func (c *Checker) mayTake(f *types.FunSym, x *syntax.Call) bool {
	if len(x.TypeArgs) > 0 && f.Name != "<init>" && len(f.TypeParams) != len(x.TypeArgs) {
		// get<String>(name) isn't a call of a get without type parameters.
		return false
	}
	f = c.ctxView(f, x)
	amap, ok := mapArgs(f, x)
	if !ok {
		return false
	}
	cl := callee{f: f, tparams: f.TypeParams, amap: amap, names: x.Names}
	if _, ok := c.contextArgs(&cl, x); !ok && !c.ignoreContexts {
		return false
	}
	for i, a := range x.Args {
		p := cl.argType(i, x.Args)
		if l, ok := a.(*syntax.Lambda); ok && !c.lambdaFits(l, p) {
			return false
		}
		if p.K == types.Invalid || p.HasParams() || p.HasVars() || isSpread(a) {
			continue
		}
		if lit := c.clArg(a); lit != nil {
			// A collection literal, as kotlinc resolves it for each
			// candidate: plusAssign(Set<String>) can't take [1, 2].
			if !c.clFits(lit, p) {
				return false
			}
			continue
		}
		if l, ok := a.(*syntax.IntLit); ok && !l.Unsigned && isUnsigned(p.NonNull()) {
			// 0xff000000 isn't a ULong: Compose's Color(Long), not the
			// constructor Color(ULong).
			return false
		}
		if l, ok := a.(*syntax.IntLit); ok && !l.Unsigned && !c.subtype(intLit(l, l.Val, p), p) {
			// 5 is no ColorValue: color(5) in button.apply { } calls
			// the enclosing Fragment's color(Int), not the button's
			// View.color(ColorValue).
			return false
		}
		if t, ok := c.peekType(a); ok && !c.subtype(t, p) {
			if _, sam := c.samValue(t, p); !sam {
				return false
			}
		}
		if cls := c.peekClass(a); cls != nil && p.K == types.Class && !cls.IsSubclassOf(p.C) {
			// A Java Collection<Long> also takes a listOf(1L).
			if ro, ok := readOnlyView(p); !ok || !cls.IsSubclassOf(ro.C) {
				return false
			}
		}
	}
	return true
}

// argTypes checks a call's arguments ahead of the call, to choose among
// candidates that mayTake can't tell apart, and returns their types: those
// of the arguments without lambdas, object expressions or jumps, which
// check without errors, and Invalid for the others. The call checks them
// again.
func (c *Checker) argTypes(x *syntax.Call) []types.Type {
	ts, _ := c.argErrors(x)
	return ts
}

// argErrors is argTypes, and reports whether an argument it checked has
// errors of its own: T::class of a T that isn't reified.
func (c *Checker) argErrors(x *syntax.Call) (ts []types.Type, bad bool) {
	ts = make([]types.Type, len(x.Args))
	// The smart casts the arguments make are the call's, once it is
	// checked: take(e as Int) on an implicit receiver isn't a useless
	// cast, as it would be if checked with e already an Int.
	sc, narrows := c.scope, slices.Clip(c.scope.narrows)
	defer func() {
		if c.scope == sc {
			sc.narrows = narrows
		}
	}()
	for i, a := range x.Args {
		ok := true
		syntax.Inspect(a, func(n any) bool {
			switch n.(type) {
			case *syntax.Lambda, *syntax.ObjectExpr, *syntax.Jump, *syntax.Assign:
				ok = false
			}
			return ok
		})
		if !ok {
			continue
		}
		n := len(c.errs)
		t := c.expr(a, noWant)
		if len(c.errs) > n {
			c.errs = c.errs[:n]
			bad = true
			continue
		}
		ts[i] = t
	}
	return ts, bad
}

// takeTypes reports whether one of fs may take a call's arguments of
// types ts, as argTypes returns them.
func (c *Checker) takeTypes(fs []*types.FunSym, x *syntax.Call, ts []types.Type) bool {
	for _, f := range fs {
		amap, ok := mapArgs(f, x)
		if !ok || f.Unsupported {
			continue
		}
		cl := callee{f: f, amap: amap, names: x.Names}
		fits := true
		for i, t := range ts {
			p := cl.argType(i, x.Args)
			if t.K == types.Invalid || p.K == types.Invalid {
				continue
			}
			if p.HasParams() || p.HasVars() {
				// Of a generic class, the argument's class must have it as
				// a supertype: an Array of pairs isn't a Map<out K, out V>.
				if pt, tt := p.Flex().NonNull(), t.Flex().NonNull(); pt.K == types.Class && !pt.IsFunc() && tt.K == types.Class && !tt.IsFunc() && !tt.HasVars() {
					if _, ok := c.asSuper(tt, pt.C); !ok {
						fits = false
						break
					}
				}
				continue
			}
			if lit, ok := x.Args[i].(*syntax.IntLit); ok && fitsLit(lit, p) {
				continue // 1 for a Long
			}
			if _, sam := c.samValue(t, p); !sam && !c.subtype(t, p) {
				fits = false
				break
			}
		}
		if fits {
			return true
		}
	}
	return false
}

// peekClass returns the class of the value of a call of a top-level
// function, without checking it, if every function the name may call
// returns that class: listOf(m) is a List, whatever its element type, so
// it can't be a Module; listOf(::A, ::B) of callable references too, so
// RuleSet(id, listOf(::A)) is a companion's invoke(id, List), not the
// constructor RuleSet(id, Map). It returns nil for other expressions,
// and calls with lambdas.
func (c *Checker) peekClass(a syntax.Expr) *types.ClassSym {
	x, ok := a.(*syntax.Call)
	if !ok || slices.ContainsFunc(x.Args, func(a syntax.Expr) bool { l, ok := a.(*syntax.Lambda); return ok && l.Ref == nil }) {
		return nil
	}
	fn, ok := x.Fun.(*syntax.Ident)
	if !ok {
		return nil
	}
	if _, _, ok := c.scope.lookup(fn.Name); ok || c.topVar(fn.Name) != nil || c.imports[fn.Name] != nil || c.pkg.Classes[fn.Name] != nil {
		return nil
	}
	if c.cls != nil && len(c.javaMethods(c.cls, fn.Name)) > 0 {
		return nil // a member of this is called
	}
	for _, r := range c.recvs {
		if cls := c.classOf(c.scope.narrowed(r.sym).NonNull()); cls == nil || len(c.javaMethods(cls, fn.Name)) > 0 {
			return nil // a member of an implicit receiver may be called
		}
	}
	fs := c.topFuns(fn.Name)
	if len(fs) == 0 {
		fs = c.kotlinFuns(fn.Name, false)
	}
	var cls *types.ClassSym
	for _, f := range fs {
		ensureFun(f)
		if !f.Resolved || f.Ret.K != types.Class || cls != nil && f.Ret.C != cls {
			return nil
		}
		cls = f.Ret.C
	}
	return cls
}

// peekType returns the type of a simple argument without checking it:
// this, a local, a literal, or a Java class's static field. It reports
// false for other expressions,
// which are checked once, when the call is resolved.
func (c *Checker) peekType(a syntax.Expr) (types.Type, bool) {
	switch a := a.(type) {
	case *syntax.This:
		if a.Label != "" {
			return types.InvalidType, false
		}
		if r := c.receiverFor(a); r != nil {
			return c.scope.narrowed(r.sym), true
		}
		if c.cls != nil {
			if n, ok := c.narrowedThis(); ok {
				return n, true
			}
			return c.cls.This(), true
		}
	case *syntax.StringLit:
		return types.StringType, true
	case *syntax.NullLit:
		return types.NullType, true
	case *syntax.BoolLit:
		return types.BoolType, true
	case *syntax.Ident:
		if _, t, ok := c.scope.lookup(a.Name); ok && t.K != types.Invalid {
			return t, true
		}
	case *syntax.Member:
		// A class path class's static field: R.color.failRed is an Int.
		if a.Safe {
			break
		}
		if cls := c.classRef(a.X); cls != nil && cls.External {
			cls.Ensure()
			if f := c.staticFieldOf(cls, a.Name); f != nil && f.Type.K != types.Invalid {
				return f.Type, true
			}
		}
	}
	return types.InvalidType, false
}

// builtinRefParams returns the parameter types of a builtin type's builtin
// member function name (see builtinFun), if it has one of the name, for
// a reference to it without an expected type.
func builtinRefParams(t types.Type, name string) ([]types.Type, bool) {
	switch {
	case t == types.StringType.Nullable() && name == "plus":
		return []types.Type{types.AnyType.Nullable()}, true // String?.plus(Any?)
	case types.MayBeNull(t) && !t.P && name == "toString":
		return nil, true // Any?.toString(), a built-in extension
	case t.Flex() == types.StringType && name == "hashCode":
		return nil, true // Any's, which String inherits: s::hashCode, of a String! too
	case t.Flex() == types.StringType && name == "equals":
		return []types.Type{types.AnyType.Nullable()}, true
	case builtinFun(t, name, 0):
		return nil, true
	case !builtinFun(t, name, 1):
		return nil, false
	case name == "equals":
		return []types.Type{types.AnyType.Nullable()}, true
	case t == types.StringType && name == "plus":
		return []types.Type{types.AnyType.Nullable()}, true
	case t == types.StringType && name == "get", name == "shl" || name == "shr" || name == "ushr":
		return []types.Type{types.IntType}, true
	case t == types.BoolType || types.BitwiseOps[name]:
		return []types.Type{t}, true
	}
	return nil, false // the numbers' operators are overloaded
}

// numberOnlyOp are the operator functions numbers have and Char doesn't.
var numberOnlyOp = map[string]bool{"unaryPlus": true, "unaryMinus": true, "times": true, "div": true, "rem": true, "mod": true}

// builtinFun reports whether a builtin type has a builtin member function
// (see builtinMember) with a name that takes n arguments.
func builtinFun(t types.Type, name string, n int) bool {
	switch {
	case t == types.StringType:
		switch name {
		case "uppercase", "lowercase", "isEmpty", "toInt", "toString", "toCharArray":
			return n == 0
		case "get", "plus":
			return n == 1
		case "substring":
			return n == 1 || n == 2
		}
	case t.IsNumeric() || t == types.CharType:
		if _, _, ok := conversion(name); ok {
			return n == 0
		}
		if k, ok := types.OperatorFuns[name]; ok && (t != types.CharType || !numberOnlyOp[name]) {
			return k == n
		}
		if (t == types.IntType || t == types.LongType) && types.BitwiseOps[name] {
			return n == 0 == (name == "inv")
		}
		if _, ok := types.CharMethods[name]; ok && t == types.CharType && n == 0 {
			return true
		}
		if rangeMember(t, name, n) {
			return true
		}
	case t == types.BoolType:
		switch name {
		case "toString", "not":
			return n == 0
		case "and", "or", "xor":
			return n == 1
		}
	}
	// Any's members, which a primitive's box has.
	return t.IsPrimitive() && (name == "equals" && n == 1 || (name == "hashCode" || name == "toString") && n == 0)
}

// stringExtBuiltin reports whether builtinFun's function name of String
// is an extension in Kotlin, of kotlin.text, rather than a member: a
// property of the name in scope, of a function type with a receiver,
// comes before it.
func stringExtBuiltin(name string) bool {
	switch name {
	case "uppercase", "lowercase", "isEmpty", "toInt", "toCharArray", "substring":
		return true
	}
	return false
}

// implicitArg passes the implicit receiver to a call of a function value
// with a receiver that leaves it out: block() for block: A.() -> R, in a
// lambda whose receiver is an A, is block(this). It passes the context
// arguments of a context function type that leaves them out too. It
// reports whether the only receiver that fits is an outer class's that a
// nested class cuts off, which it reports as K2 does.
func (c *Checker) implicitArg(x *syntax.Call, ft types.Type) bool {
	defer c.implicitContexts(x, ft)
	k := ft.Contexts()
	if !ft.IsExtFunc() || len(x.Args) != ft.A.Len()-2-k {
		return false
	}
	recv := ft.A.Get(k).T
	for i := len(c.recvs) - 1; i >= 0; i-- {
		r := &c.recvs[i]
		if c.subtype(c.scope.narrowed(r.sym), recv) {
			x.Args = append([]syntax.Expr{recvThis(r, x.P)}, x.Args...)
			if x.Names != nil {
				x.Names = append([]string{""}, x.Names...)
			}
			c.dslInvoke(x, r.sym)
			return false
		}
	}
	if c.cls != nil && c.subtype(c.cls.This(), recv) {
		this := &syntax.This{}
		this.P = x.P
		x.Args = append([]syntax.Expr{this}, x.Args...)
		if x.Names != nil {
			x.Names = append([]string{""}, x.Names...)
		}
		c.dslInvoke(x, nil)
		return false
	}
	if _, ok := x.Fun.(*syntax.Ident); ok && !recv.HasParams() && !recv.HasVars() {
		// callback() in a nested class of an Outer.() -> Unit callback:
		// the Outer it would take is cut off.
		for _, o := range c.inaccessibleOuters() {
			if c.subtype(o.This(), recv) {
				c.errorf(x.Fun.Pos(), "INACCESSIBLE_OUTER_CLASS_RECEIVER", "outer class '%s' of non-inner class cannot be used as receiver", o.DisplayName())
				return true
			}
		}
	}
	return false
}

// lambdaRecvArg passes, as K2 does, an implicit receiver as the first
// argument of call x of a lambda or an anonymous function written as its
// callee, of type ft, that leaves out its first argument alone: in a
// member of Foo, { d: Foo -> }() is { d: Foo -> }(this). The innermost
// receiver whose type fits is taken, else the innermost, whose argument
// type mismatch is reported at its declaration, as kotlinc does: the
// class, or the lambda it is the receiver of. In a constructor's
// delegation call, where the class's this isn't yet, the lambda is
// INSTANCE_ACCESS_BEFORE_SUPER_CALL (instanceAccessBeforeSuperCallErrorOnRed.kt).
// Where it reports an error, lambdaRecvArg checks the call itself, and
// reports whether it did.
func (c *Checker) lambdaRecvArg(x *syntax.Call, ft types.Type) bool {
	l, ok := x.Fun.(*syntax.Lambda)
	if !ok || l.Ref != nil || l.AnonNamed || x.Recv || x.Names != nil || !ft.IsFunc() || ft.IsExtFunc() || ft.Contexts() > 0 || ft.A.Len() < 2 || len(x.Args) != ft.A.Len()-2 {
		return false
	}
	first := ft.A.Get(0).T
	if first.HasParams() || first.HasVars() {
		return false
	}
	mismatch := func(p syntax.Pos, t types.Type) {
		// Once, as kotlinc reports the same diagnostic: the class's
		// this, of each call in its code.
		msg := fmt.Sprintf("type mismatch: inferred type is %s but %s was expected", t, first)
		if !c.hasErrorAt(p, msg) {
			c.errorf(p, "ARGUMENT_TYPE_MISMATCH", "%s", msg)
		}
	}
	classAt := func(k *types.ClassSym) syntax.Pos {
		if d, ok := k.Decl.(*syntax.ClassDecl); ok {
			return d.Modifiers.Start(d.P)
		}
		return x.P
	}
	if c.cls == nil && !c.inStaticMember && len(c.recvs) == 0 {
		if k := c.headerCls(); k != nil && !k.Object && !k.Interface {
			c.errorf(l.P, "INSTANCE_ACCESS_BEFORE_SUPER_CALL", "cannot access '<this>' before the instance has been initialized")
			if !c.subtype(k.This(), first) {
				mismatch(classAt(k), k.This())
			}
			c.expr(l, noWant)
			c.args(x, nil)
			return true
		}
		return false
	}
	type cand struct {
		arg syntax.Expr
		t   types.Type
		at  syntax.Pos
	}
	var cands []cand
	for i := len(c.recvs) - 1; i >= 0; i-- {
		r := &c.recvs[i]
		at := x.P
		switch o := r.owner.(type) {
		case *syntax.Lambda:
			at = o.P
		case *syntax.FunDecl:
			at = o.Modifiers.Start(o.P)
		}
		cands = append(cands, cand{recvThis(r, x.P), c.scope.narrowed(r.sym), at})
	}
	if c.cls != nil {
		this := &syntax.This{Class: true, Implicit: true}
		this.P = x.P
		cands = append(cands, cand{this, c.cls.This(), classAt(c.cls)})
	}
	if len(cands) == 0 {
		return false
	}
	i := slices.IndexFunc(cands, func(k cand) bool { return !k.t.HasVars() && c.subtype(k.t, first) })
	if i < 0 {
		// The innermost, reported at its declaration.
		mismatch(cands[0].at, cands[0].t)
		c.expr(l, noWant)
		c.args(x, nil)
		return true
	}
	x.Args = append([]syntax.Expr{cands[i].arg}, x.Args...)
	return false
}

// memberExtFirst reports whether x.f() calls a member of x, or a function
// f, rather than a property f in scope of function type with a receiver:
// as in Kotlin, x's members come first, then each level of scope in turn,
// whose functions come before its properties' invoke. At the level of a
// class, its member extensions come before its properties; a top-level
// property of the file's package comes after the package's extensions and
// those imported by name, but before those of the star and the default
// imports: val repeat: String.(Int) -> String is invoked by "ab".repeat(3),
// not kotlin.text's repeat. ktor's DelegatingMutableSet has a convert:
// To.() -> From property and a Collection<To>.convert() member extension,
// which elements.convert() calls; clikt calls the transformEach property
// of an option, the implicit receiver, in an object expression in a class
// with one too.
func (c *Checker) memberExtFirst(fn *syntax.Member, x *syntax.Call) bool {
	rt, ok := c.peekType(fn.X)
	if lit, isLit := fn.X.(*syntax.IntLit); isLit && !lit.Unsigned {
		rt, ok = types.IntType, true // 5.b()
		if lit.Long {
			rt = types.LongType
		}
	}
	if !ok {
		if !simpleExpr(fn.X) {
			return false
		}
		// Checked again when the call is resolved.
		n := len(c.errs)
		rt = c.expr(fn.X, noWant)
		if len(c.errs) > n {
			c.errs = c.errs[:n]
			return false
		}
	}
	rt = rt.Flex()
	anyArgs := 0
	if fn.Name == "equals" {
		anyArgs = 1
	}
	// Of a written receiver, kotlin.String's members are its own: its JDK
	// methods, as JDK 11's repeat(int), and kotlin.text's extensions that
	// builtinFun has come after a property in scope other than the
	// default imports. With an implicit receiver, which this.f() for f()
	// is, kotlinc calls kotlin.text's: with("q") { repeat(2) } is "qq".
	str := rt == types.StringType && fn.Written
	if !types.MayBeNull(rt) && (builtinFun(rt, fn.Name, len(x.Args)) && !(str && stringExtBuiltin(fn.Name)) || anyMember[fn.Name] && len(x.Args) == anyArgs) {
		// A built-in member, as String's hashCode(): a local val
		// hashCode = Z::hashCode doesn't shadow it.
		return true
	}
	cls := c.classOf(rt.NonNull())
	if cls == nil {
		cls = c.jvmClass(rt.NonNull())
	}
	if cls != nil && !types.MayBeNull(rt) {
		cls.Ensure()
		ms := c.javaMethods(cls, fn.Name)
		if str {
			ms = kotlinStringMembers(ms)
		}
		if slices.ContainsFunc(ms, func(f *types.FunSym) bool { return c.mayTake(f, x) }) {
			return true
		}
		// A property of a written receiver whose value can't be invoked
		// with the arguments gives way, as an inapplicable candidate in
		// K2: b.style() for a style: B.() -> B in scope and
		// Notification.Builder's getStyle(), whose Style has no invoke,
		// is style(b).
		if p := c.userProp(cls, fn.Name); !cls.External && p != nil {
			// So does one of a function type with a receiver that only
			// an implicit receiver could pass, which a property of a
			// written receiver doesn't take (see invokeValue).
			return !fn.Written || !c.invokedWithImplicit(p, x) && c.invokeFits(p, x)
		}
		if cls.External && !str && c.hasProp(cls, fn.Name) {
			// Not a JDK getter of String's, as isBlank(), which Kotlin's
			// String doesn't have as a property either.
			n := len(c.errs)
			pt, _ := c.propOn(rt, fn.Name)
			c.errs = c.errs[:n]
			return c.invokeFitsType(pt, x)
		}
	}
	if c.topExtFuncVar(fn.Name) && c.extPropInvoked(fn, rt, c.classOf(rt.NonNull()), x) {
		// A top-level val b: Int.() -> Int gives way to an extension
		// property of the receiver, invoked: 5.b() is val Int.b: () ->
		// String's, as in K2 (KT-64891).
		return true
	}
	if c.topExtFuncVar(fn.Name) && c.extAtTopVarLevel(fn.Name, rt, x) {
		return true
	}
	if v, vd := c.scope.find(fn.Name); v != nil {
		// A local extension function as close as the local, as in
		// Kotlin, where a level of scope's functions come before its
		// properties' invoke: fun String.foo() over val foo: String.() ->.
		fs, fd := c.scope.findFuns(fn.Name)
		return fd >= vd && slices.ContainsFunc(fs, func(f *types.FunSym) bool {
			return f.Ext && c.recvFits(rt, f.Recv) && c.mayTake(f, x)
		})
	}
	if c.cls == nil || c.userProp(c.cls, fn.Name) == nil {
		return false
	}
	return slices.ContainsFunc(memberExtMethods(c.cls, fn.Name), func(f *types.FunSym) bool {
		return c.recvFits(rt, f.Recv) && c.recvTakes(rt, f.Recv) && c.mayTake(f, x)
	})
}

// extAtTopVarLevel reports whether an extension function name, which
// x.f() on a receiver of type rt may call, is at the level of scope of
// the top-level property name or before it, and so comes before its
// invoke: one imported by name or of the file's package, and for a
// property of a star or a default import, one of the star imports. The
// default imports' functions come after a property of any other level.
func (c *Checker) extAtTopVarLevel(name string, rt types.Type, x *syntax.Call) bool {
	v := c.topVar1(name)
	if v == nil {
		return false
	}
	fs := slices.Concat(c.funImports[name], c.userFuns[name], c.funsOf(c.pkg, name))
	if v != c.userVars[name] && v != c.fileVars[name] && v != c.pkg.Vars[name] && v != c.pkg.PrivateVars[name] {
		for _, p := range c.userStars {
			fs = append(fs, c.funsOf(p, name)...)
		}
	}
	return slices.ContainsFunc(fs, func(f *types.FunSym) bool {
		return f.Ext && c.funVisible(f) && c.recvFits(rt, f.Recv) && c.mayTake(f, x)
	})
}

// invokedWithImplicit reports whether call x of property p's value, of a
// function type with a receiver, leaves out the receiver argument.
func (c *Checker) invokedWithImplicit(p *types.VarSym, x *syntax.Call) bool {
	if p.InProgress {
		return false
	}
	ensureVar(p)
	ft := p.Type.Flex().NonNull()
	return ft.IsExtFunc() && len(x.Args) == ft.A.Len()-2-ft.Contexts()
}

// simpleExpr reports whether an expression may be checked twice: a name, or
// a chain of member accesses and calls without lambdas on one.
func simpleExpr(e syntax.Expr) bool {
	switch e := e.(type) {
	case *syntax.Ident, *syntax.This:
		return true
	case *syntax.Member:
		return simpleExpr(e.X)
	case *syntax.Call:
		return !hasLambda(e.Args) && simpleExpr(e.Fun)
	}
	return false
}

// implicitExtFuncProp returns the type of the program's extension
// property name of an implicit receiver, the innermost first, if its value
// is of a function type with a receiver: b.foo() in with(a) { } invokes
// a.foo with b for a val A.foo: B.() -> Unit, as in K2, which takes the
// property's receiver from the implicit ones and b as the invoke's.
func (c *Checker) implicitExtFuncProp(name string) (types.Type, bool) {
	vals := c.implicitVals()
	gs := append(append([]*types.FunSym(nil), c.userExtProps[name]...), c.pkg.ExtProps[name]...)
	for _, p := range c.userStars {
		gs = append(gs, p.ExtProps[name]...)
	}
	for _, v := range vals {
		if cls := c.classOf(v.t); cls != nil && !cls.External {
			gs = append(gs, memberExtProps(cls, name)...)
		}
	}
	if len(gs) == 0 {
		return types.InvalidType, false
	}
	for _, g := range gs {
		if g.InProgress && !g.Resolved {
			// Its type is being inferred: in val String.bar's getter,
			// Foo::bar is no invoke of this.bar.
			return types.InvalidType, false
		}
	}
	for _, v := range vals {
		t := v.t
		if v.sym != nil {
			t = c.scope.narrowed(v.sym)
		}
		probe := &syntax.Member{Name: name}
		n := len(c.errs)
		pt, ok := c.extProp(probe, t)
		c.errs = c.errs[:n]
		if ok {
			return pt, pt.Flex().IsExtFunc()
		}
	}
	return types.InvalidType, false
}

// extFuncVar returns the type of a local or a property of the enclosing
// class with a name, if it is a function type with a receiver: x.f() calls
// it with x as the receiver. In an object expression, the classes around
// it count too: ktor's DelegatingMutableSet calls its convertTo: From.() ->
// To in an iterator object's next().
//
// A property whose type is being inferred, or whose inference runs into
// a cycle, isn't invoked, and c.orderDependent is set to it: K2 reports
// x.f() then as IMPLICIT_PROPERTY_TYPE_MAKES_BEHAVIOR_ORDER_DEPENDANT, as
// declared after the call, the property would be invoked if its type
// allowed. Its inference is otherwise run, in which a cycle is reported
// at its references, as K2 does.
func (c *Checker) extFuncVar(name string, recv syntax.Expr) (types.Type, bool) {
	c.orderDependent = nil
	if _, t, ok := c.scope.lookup(name); ok {
		return t, t.Flex().IsExtFunc()
	}
	prop := func(p *types.VarSym) (types.Type, bool) {
		d, _ := p.Decl.(*syntax.PropDecl)
		if p.InProgress {
			// Being inferred, as aliases in val aliases =
			// command.aliases(): x.f() calls a function.
			if d != nil && d.Type == nil && d.DelegateOf == nil && d.Field == nil && c.inferring != any(p) {
				// Not in its own initializer, a loop of one, which K2
				// doesn't report: val d = O1.d().
				c.orderDependent = p
			}
			return types.InvalidType, false
		}
		if d != nil && d.Field != nil && d.Field.Sym != nil && d.Field.Sym.InProgress {
			// So is its delegate: val enabled by lazy { checker.enabled() }.
			return types.InvalidType, false
		}
		ensureVar(p)
		if p.RanIntoCycle && d != nil && d.Type == nil && d.Field == nil {
			c.orderDependent = p
		}
		return p.Type, p.Type.Flex().IsExtFunc()
	}
	// The implicit receivers of lambdas and extensions come first: 5.foo()
	// in with(a) { ... } calls a's foo: Int.() -> Int.
	for i := len(c.recvs) - 1; i >= 0; i-- {
		if c.recvs[i].outer {
			continue
		}
		if cls := c.classOf(c.recvs[i].sym.Type); cls != nil && !cls.External {
			if p := c.userProp(cls, name); p != nil {
				return prop(p)
			}
		}
	}
	if this, ok := recv.(*syntax.This); !ok || !this.Implicit && !this.Class {
		// Written: an implicit receiver's this is the property's own
		// receiver, which the invoke's comes from too.
		if t, ok := c.implicitExtFuncProp(name); ok {
			return t, true
		}
	}
	if cls := c.ownCls(); cls != nil {
		if p := c.userProp(cls, name); p != nil {
			return prop(p)
		}
	}
	for i := len(c.recvs) - 1; i >= 0; i-- {
		if !c.recvs[i].outer {
			continue
		}
		if cls := c.classOf(c.recvs[i].sym.Type); cls != nil && !cls.External {
			if p := c.userProp(cls, name); p != nil {
				return prop(p)
			}
		}
	}
	if v := c.topVar(name); v != nil && !v.InProgress {
		ensureVar(v)
		return v.Type, v.Type.Flex().IsExtFunc() // a top-level one: clikt's conversion
	}
	return types.InvalidType, false
}

// extRefLocal reports whether name is a local val holding an unbound
// reference to an extension function, A?::foo, whose value Kotlin calls
// with a receiver too, as an extension: null.a().
func (c *Checker) extRefLocal(name string) bool {
	if c.scope == nil {
		return false
	}
	v, _, ok := c.scope.lookup(name)
	if !ok {
		return false
	}
	s, ok := v.Decl.(*syntax.VarStmt)
	if !ok || s.Mutable || s.Type != nil {
		return false
	}
	l, ok := s.Init.(*syntax.Lambda)
	return ok && extRef(l)
}

// extRef reports whether checked lambda l is an unbound reference to an
// extension function, A::foo.
func extRef(l *syntax.Lambda) bool {
	if l.Ref == nil || l.Ref.X == nil && l.Ref.Type == nil || l.Ref.Bound != nil || l.Body == nil || len(l.Body.Stmts) != 1 {
		return false
	}
	es, ok := l.Body.Stmts[0].(*syntax.ExprStmt)
	if !ok {
		return false
	}
	call, ok := es.X.(*syntax.Call)
	return ok && call.Sym != nil && call.Sym.Ext
}

// extRefValue reports whether checked expression f, the callee of
// r.(f)(), is an unbound reference to an extension function or a local
// val holding one: K2 types it as an extension function's KFunction, so
// r is passed as its receiver, its invoke's first argument.
func (c *Checker) extRefValue(f syntax.Expr) bool {
	switch f := f.(type) {
	case *syntax.Ident:
		return c.extRefLocal(f.Name)
	case *syntax.Lambda:
		return extRef(f)
	}
	return false
}

// callBound returns the bound of a type parameter t with several bounds
// whose member function name a call x calls, as boundWith does, but of
// the bounds with one of n parameters the one whose result is the most
// specific: B's foo(): String for T : A, T : B, of A's foo(): Any?, as
// the intersection type's member overrides both, and of a platform type
// and another, the other.
func (c *Checker) callBound(t types.Type, x *syntax.Call, name string) types.Type {
	has := func(cls *types.ClassSym) bool {
		return len(c.javaMethods(cls, name)) > 0 || !cls.External && c.userProp(cls, name) != nil
	}
	b := c.boundWith(t, has)
	if b == t || x.Names != nil {
		return b
	}
	if t.IsIntersection() && len(x.Args) > 0 {
		// An intersection's members are those of all its components, of
		// which a call picks one that takes its arguments: x.add(1) for
		// an x of StringSet & ArrayList (raw) is the raw list's.
		var others []types.Type
		for _, o := range t.Param().Bounds {
			if o = o.NonNull(); o != b {
				if cls := c.classOf(o); cls != nil && has(cls) {
					others = append(others, o)
				}
			}
		}
		if len(others) > 0 {
			ts := c.argTypes(x)
			if !c.membersTake(b, name, x, ts) {
				for _, o := range others {
					if c.membersTake(o, name, x, ts) {
						return o
					}
				}
			}
		}
	}
	ret := func(b types.Type) (types.Type, bool) {
		cls := c.classOf(b)
		if cls == nil {
			return types.Type{}, false
		}
		var r types.Type
		n := 0
		for _, f := range c.javaMethods(cls, name) {
			if len(f.Params) == len(x.Args) && len(f.TypeParams) == 0 {
				ensureFun(f)
				r = c.memberSubst(b, f.Owner).Apply(f.Ret)
				n++
			}
		}
		return r, n == 1
	}
	best, bt := b, types.Type{}
	if r, ok := ret(b); ok {
		bt = r
	} else {
		return b
	}
	for _, o := range t.Param().Bounds {
		o = o.NonNull()
		if cls := c.classOf(o); cls == nil || !has(cls) {
			continue
		}
		// A Java method's platform result yields to a Kotlin one it
		// takes, as in K2: foo() of A & B, for A's String foo() and B's
		// foo(): String?, is a String?, whichever is cast to first.
		if r, ok := ret(o); ok && (!c.subtype(bt, r) && c.subtype(r, bt) || bt.P && !r.P && c.subtype(r, bt)) {
			best, bt = o, r
		}
	}
	return best
}

// topExtFuncVar reports whether the function value with a receiver that
// x.name() would call is a top-level property: no implicit receiver nor
// enclosing class has a property of the name.
func (c *Checker) topExtFuncVar(name string) bool {
	if v, _ := c.scope.find(name); v != nil && v.Kind != types.Global || v == nil && c.topVar(name) == nil {
		return false
	}
	if c.cls != nil && c.memberProp(c.cls, name) != nil {
		return false
	}
	for _, r := range c.recvs {
		if cls := c.classOf(r.sym.Type); cls != nil && c.hasProp(cls, name) {
			return false
		}
	}
	return true
}

// headerFieldRead reports x, this.p in a class's header (the arguments of
// its supertype's or its constructors' calls, its constructors' default
// values), as kotlinc's UNINITIALIZED_VARIABLE if p is a property its body
// declares with a backing field or a delegate: not a constructor's
// property, an inherited one, one with only a getter, or a lateinit var.
// this itself is reported as INSTANCE_ACCESS_BEFORE_SUPER_CALL.
func (c *Checker) headerFieldRead(x *syntax.Member) {
	th, ok := x.X.(*syntax.This)
	k := c.staticCls
	if !ok || c.cls != nil || k == nil || k.Object {
		return
	}
	if name := k.DisplayName(); th.Label != "" && th.Label != name[strings.LastIndexByte(name, '.')+1:] {
		return
	}
	cd, ok := k.Decl.(*syntax.ClassDecl)
	if !ok {
		return
	}
	for _, m := range cd.Members {
		pd, ok := m.(*syntax.PropDecl)
		if !ok || pd.Name != x.Name || pd.Recv != nil || pd.DelegateOf != nil || pd.Lateinit || pd.Abstract {
			continue
		}
		if pd.Field != nil || pd.Init != nil || pd.BackingField != nil || pd.Getter == nil && pd.Setter == nil {
			c.errorf(syntax.StartPos(x), "UNINITIALIZED_VARIABLE", "variable '%s' must be initialized", x.Name)
		}
		return
	}
}

// conventionOperator reports whether f may be called by an operator
// convention: it is marked operator, or is a Java method, which needs no
// modifier.
func conventionOperator(f *types.FunSym) bool {
	return f.Operator || f.Owner != nil && isJavaClass(f.Owner)
}

// inferTakes reports whether one of cands may take call x's arguments,
// of types ts as argTypes returns them, once its type variables are
// inferred from them. As in K2, a generic candidate whose constraints
// contradict each other, whose variables fall outside their declared
// bounds (foo(a, b) for a fun <T : A> foo(x: T, y: T) and a b of a B),
// or whose variable's upper constraints have an empty intersection
// (INFERRED_TYPE_VARIABLE_INTO_EMPTY_INTERSECTION_WARNING), doesn't
// apply, so that resolution goes on to the next level of scope. A
// candidate without type parameters is judged by takeTypes. It reports
// true where it can't tell: explicit type arguments, or an argument
// other than a lambda whose type argTypes doesn't give.
func (c *Checker) inferTakes(cands []callee, x *syntax.Call, ts []types.Type) bool {
	if len(x.TypeArgs) > 0 {
		return true
	}
	for i, t := range ts {
		if _, lambda := x.Args[i].(*syntax.Lambda); t.K == types.Invalid && !lambda {
			return true
		}
	}
	takes := false
	c.quietly(func() {
		for _, cl := range cands {
			if cl.f.Hidden || cl.f.Unsupported {
				continue
			}
			amap, ok := mapArgs(cl.f, x)
			if !ok {
				continue
			}
			if len(cl.tparams) == 0 {
				if c.takeTypes([]*types.FunSym{cl.f}, x, ts) {
					takes = true
					return
				}
				continue
			}
			cl.amap, cl.names = amap, x.Names
			cd := &candidate{callee: cl, sys: newSystem(c)}
			cd.sub = cd.sys.fresh(cl.tparams, cl.recv, x.P)
			cd.params = make([]types.Type, len(x.Args))
			for j := range x.Args {
				cd.params[j] = cd.sub.ApplyParam(cl.argType(j, x.Args))
			}
			if ok := c.applicable([]*candidate{cd}, x, ts, nil, false); len(ok) > 0 && !c.emptyUppers(ok[0]) {
				takes = true
				return
			}
		}
	})
	return takes
}
