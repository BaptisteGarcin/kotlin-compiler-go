package check

import (
	"slices"
	"strings"

	"github.com/barteo/kotlin-compiler-go/internal/syntax"
	"github.com/barteo/kotlin-compiler-go/internal/types"
)

// Classifiers of star imports.
//
// As in K2, the classifiers that a file's own star imports give a name
// are of one level, after the explicit imports and the file's package,
// and two distinct ones are ambiguous: import a.*, import b.* that both
// have a class X make the type X an error. Where the name is a qualifier
// of a value, Some.foo, the one of them that is a value, an object or a
// class with a companion, is meant, and only two such are ambiguous.

// starClassifiers returns the distinct classifiers that the file's own
// star imports give a simple name, if they are the nearest that do:
// nothing local, nested, explicitly imported or of the file's package
// has the name.
func (c *Checker) starClassifiers(name string) []classifier {
	if kotlinTypes[name] || builtinClasses[name] {
		return nil
	}
	return c.starNearest(name)
}

// starNearest is starClassifiers, also of the names of the classes built
// into the compiler, as Map, which a qualifier resolves through the scopes
// as any other name (see starQualifierDefault).
func (c *Checker) starNearest(name string) []classifier {
	if strings.Contains(name, ".") {
		return nil
	}
	if c.scope != nil && c.scope.findClass(name) != nil {
		return nil
	}
	if _, ok := c.imports[name]; ok {
		return nil
	}
	if _, ok := c.aliasImports[name]; ok {
		return nil
	}
	if c.nestedClassifier(name) != (classifier{}) {
		return nil
	}
	ks, ok := c.starCache[name]
	if !ok {
		ks = c.starClassifiers1(name, true)
		c.starCache[name] = ks
	}
	return ks
}

func (c *Checker) starClassifiers1(name string, visibleOnly bool) []classifier {
	if cls, ok := c.pkg.Classes[name]; ok && !c.privateElsewhere(classifier{cls: cls}) {
		return nil
	}
	if a, ok := c.pkg.Aliases[name]; ok && !c.privateElsewhere(classifier{alias: a}) {
		return nil
	}
	ext := c.u.ext
	own := strings.ReplaceAll(c.file.Package, ".", "/")
	if ext.hasPackage(own) {
		if ext.kotlin && ext.pkgClass(c.file.Package, name) != nil || ext.class(qualified(own, name)) != nil {
			return nil
		}
	}
	var out []classifier
	var targets []any // what each of out is, a typealias's class
	add := func(k classifier) {
		if visibleOnly && !c.starVisible(k) {
			return
		}
		var t any = k.cls
		if k.alias != nil {
			t = k.alias
			if cls := c.aliasClass(k.alias); cls != nil {
				t = cls
			}
		}
		if !slices.Contains(targets, t) {
			out, targets = append(out, k), append(targets, t)
		}
	}
	for _, p := range c.userStars {
		if cls, ok := p.Classes[name]; ok {
			add(classifier{cls: cls})
		}
		if a, ok := p.Aliases[name]; ok {
			add(classifier{alias: a})
		}
	}
	for _, owner := range c.starOwners {
		if cls := c.nestedOf(owner, name); cls != nil {
			add(classifier{cls: cls})
		}
	}
	for i, r := range c.starPkgs() {
		if c.stars[i] == own {
			continue // the file's package, of the level above
		}
		if ext.kotlin {
			if cls := ext.pkgClassIn(r, name); cls != nil {
				add(classifier{cls: cls})
			} else if a := ext.pkgAliasIn(r, name); a != nil {
				add(classifier{alias: a})
			}
		} else if cls := ext.classIn(r.path, r.hash, name); cls != nil {
			add(classifier{cls: cls})
		}
	}
	return out
}

// invisibleStarsOnly reports whether simple name name is a classifier of
// several of the file's star imports, none of which the file can see,
// and of no nearer scope: a type of the name is K2's NONE_APPLICABLE,
// not the INVISIBLE_REFERENCE of one of them
// (contextSensitiveResolutionUsingExpectedType/typePosition/ambiguouslyImportedInvisible.kt).
func (c *Checker) invisibleStarsOnly(name string) bool {
	if c.starFallback || kotlinTypes[name] || builtinClasses[name] || len(c.starNearest(name)) > 0 {
		return false
	}
	if strings.Contains(name, ".") || c.scope != nil && c.scope.findClass(name) != nil || c.nestedClassifier(name) != (classifier{}) {
		return false
	}
	if _, ok := c.imports[name]; ok {
		return false
	}
	if _, ok := c.aliasImports[name]; ok {
		return false
	}
	return len(c.starClassifiers1(name, false)) > 1
}

// starAmbiguity reports a simple name of a type that two of the file's
// star imports give, and true if it did.
func (c *Checker) starAmbiguity(name string, p syntax.Pos) bool {
	if c.starFallback {
		return false
	}
	// A class deprecated with level HIDDEN gives way to the others.
	n := 0
	for _, k := range c.starClassifiers(name) {
		if !hiddenClass(k.cls) {
			n++
		}
	}
	if n > 1 {
		c.errorf(p, "OVERLOAD_RESOLUTION_AMBIGUITY", "overload resolution ambiguity: %s is a classifier of more than one star import", name)
		return true
	}
	return false
}

// ambiguousCtor reports whether two explicit imports, or two of the
// file's star imports, give classifiers of a simple name, the nearest
// that do, which no default import has either: K2 calls none of their
// constructors. With import java.util.*, import some.* that both have a
// HashMap, HashMap() is kotlin.collections.HashMap's.
func (c *Checker) ambiguousCtor(name string) bool {
	if c.scope != nil && c.scope.findClass(name) != nil || c.nestedClassifier(name) != (classifier{}) {
		return false
	}
	// So of several none of which the file can see: Left() of
	// import a.*, import b.*, each with a private class Left.
	return (c.conflictingImports[name] || !c.starFallback && len(c.starClassifiers(name)) > 1 || c.invisibleStarsOnly(name)) && !c.defaultClassifier(name)
}

// starQualifierAmbiguity reports a simple name that qualifies a member,
// Some.foo, and that star imports give two classifiers of: kotlinc
// takes the one that is a value, and reports two, or none if no default
// import has the name either, and the member x unresolved. It reports
// true if it reported.
func (c *Checker) starQualifierAmbiguity(id *syntax.Ident, x *syntax.Member) bool {
	if c.isVar(id.Name) {
		return false
	}
	ks := c.starClassifiers(id.Name)
	if len(ks) < 2 || c.starQualifierDefault(id.Name) != nil {
		// The default import's, as a qualifier (see classRef).
		return false
	}
	values := 0
	for _, k := range ks {
		cls := k.cls
		if k.alias != nil {
			cls = c.aliasClass(k.alias)
		}
		if cls != nil && objectOf(cls) != nil {
			values++
		}
	}
	switch {
	case values > 1:
		c.errorf(id.P, "OVERLOAD_RESOLUTION_AMBIGUITY", "overload resolution ambiguity: %s is a classifier of more than one star import", id.Name)
		c.errorf(x.P, "UNRESOLVED_REFERENCE", "unresolved reference: %s", x.Name)
		return true
	case values == 0 && !c.defaultClassifier(id.Name):
		// K2's candidates are the classifiers, none of which is a value.
		c.errorf(id.P, "NONE_APPLICABLE", "none of the following candidates is applicable: none of the classifiers named %s that star imports give is a value", id.Name)
		c.errorf(x.P, "UNRESOLVED_REFERENCE", "unresolved reference: %s", x.Name)
		return true
	}
	return false
}

// defaultClassifier reports whether a default import gives a classifier
// of name.
func (c *Checker) defaultClassifier(name string) bool {
	ext := c.u.ext
	if ext.kotlin {
		for _, r := range ext.defaultRefs() {
			if ext.pkgClassIn(r, name) != nil || ext.pkgAliasIn(r, name) != nil {
				return true
			}
		}
	}
	return ext.classIn("java/lang", javaLangHash, name) != nil
}

// defaultClass returns the class that a default import gives name, a
// typealias's class for a typealias.
func (c *Checker) defaultClass(name string) *types.ClassSym {
	ext := c.u.ext
	if ext.kotlin {
		for _, r := range ext.defaultRefs() {
			if c.renamedAway(r.name, name) {
				continue
			}
			if cls := ext.pkgClassIn(r, name); cls != nil {
				return cls
			}
			if a := ext.pkgAliasIn(r, name); a != nil {
				return c.aliasClass(a)
			}
		}
	}
	if c.renamedAway("java.lang", name) {
		return nil
	}
	return ext.classIn("java/lang", javaLangHash, name)
}

// starQualifierDefault returns the class that a default import gives
// simple name name, the root of a qualifier, where the file's star
// imports give two or more classifiers of it, the nearest that do. As
// K2's resolveRootPartOfQualifier, which a receiver that resolves only to
// classifiers is resolved by again, a qualifier skips a scope whose
// classifiers are ambiguous for the next one: of import java.util.* and
// import some.*, each with a Map, Map.of() is kotlin.collections.Map's,
// and of is unresolved, even if some.Map has a companion with an of.
func (c *Checker) starQualifierDefault(name string) *types.ClassSym {
	if c.isVar(name) {
		return nil
	}
	if kotlinTypes[name] {
		return nil
	}
	n := 0
	for _, k := range c.starNearest(name) {
		if !hiddenClass(k.cls) {
			n++
		}
	}
	if n < 2 {
		return nil
	}
	return c.defaultClass(name)
}

// starVisible reports whether a star import gives classifier k: not one
// the file can't see, such as a package-private Java class of another
// package or a private nested class.
func (c *Checker) starVisible(k classifier) bool {
	if k.alias != nil || c.privateElsewhere(k) {
		return !c.privateElsewhere(k)
	}
	cls := k.cls
	if !cls.External {
		return c.classVisible(cls)
	}
	cls.Ensure()
	return !cls.Missing && (!cls.Private || cls.PackagePrivate && c.samePackage(cls) || cls.Internal && c.file.SuppressInvisible)
}

// hiddenOnly reports whether simple name name, which resolves to class
// cls, does so only because every classifier the file's imports and
// package give of it is a class deprecated with level HIDDEN, and there
// are several: K2 finds none applicable. Within such a class, its name
// is its own.
func (c *Checker) hiddenOnly(name string, cls *types.ClassSym) bool {
	if strings.Contains(name, ".") || !hiddenClass(cls) {
		return false
	}
	for _, k := range []*types.ClassSym{c.cls, c.lookupCls} {
		for ; k != nil; k = k.Outer {
			if k == cls {
				return false
			}
		}
	}
	seen := map[*types.ClassSym]bool{}
	add := func(k *types.ClassSym) {
		if hiddenClass(k) {
			seen[k] = true
		}
	}
	add(c.imports[name])
	add(c.pkg.Classes[name])
	for _, k := range c.starClassifiers1(name, true) {
		add(k.cls)
	}
	return len(seen) > 1
}
