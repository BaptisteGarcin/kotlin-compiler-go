package types

// Abbrev is what a type keeps, beside the type itself, of the typealiases
// it was written as: kotlinc keeps them as the type's abbreviations, at
// every level, through inference too, and writes them in metadata. A
// declaration whose type is inferred from an expression of an alias type,
// val r = f() for an f returning an Id, has the alias as its type's
// abbreviation.
//
// Abbrev is passive: no check reads it, and types compare equal whatever
// their abbreviations. It is kept apart from Type, on the declarations
// whose types are inferred (VarSym.Abbrev, FunSym.RetAbbrev), and on the
// declarations of the class path whose metadata has abbreviations.
type Abbrev struct {
	// Alias is the typealias the type is written as, or nil; Lib is the
	// class id of a typealias of the class path read from metadata,
	// kotlin/collections/ArrayList, used where Alias is nil.
	Alias *AliasSym
	Lib   string
	// AliasArgs are the alias's type arguments, and AliasArgAbbrevs their
	// own abbreviations, by index (nil where they have none).
	AliasArgs       []Arg
	AliasArgAbbrevs []*Abbrev
	// AliasNullable is set on the abbreviation of a nullable type written
	// as Alias?.
	AliasNullable bool
	// Args are the abbreviations of the type's arguments, by index of its
	// Args (nil where they have none). Those of a function type are its
	// parameters' and its result's, as its class's arguments.
	Args []*Abbrev
}

// Aliased reports whether the type itself is written as a typealias.
func (a *Abbrev) Aliased() bool { return a != nil && (a.Alias != nil || a.Lib != "") }

// Empty reports whether a keeps no typealias, at any level.
func (a *Abbrev) Empty() bool {
	if a == nil {
		return true
	}
	if a.Aliased() {
		return false
	}
	for _, b := range a.Args {
		if !b.Empty() {
			return false
		}
	}
	return true
}

// OrNil returns a, or nil if it is empty.
func (a *Abbrev) OrNil() *Abbrev {
	if a.Empty() {
		return nil
	}
	return a
}

// Arg returns the abbreviation of the type's i-th argument, nil if none.
func (a *Abbrev) Arg(i int) *Abbrev {
	if a == nil || i < 0 || i >= len(a.Args) {
		return nil
	}
	return a.Args[i]
}

// Equal reports whether a and b keep the same typealiases.
func (a *Abbrev) Equal(b *Abbrev) bool {
	if a.Empty() || b.Empty() {
		return a.Empty() && b.Empty()
	}
	if a.Alias != b.Alias || a.Lib != b.Lib || a.AliasNullable != b.AliasNullable || len(a.AliasArgs) != len(b.AliasArgs) {
		return false
	}
	for i := range a.AliasArgs {
		if a.AliasArgs[i] != b.AliasArgs[i] || !abbrevAt(a.AliasArgAbbrevs, i).Equal(abbrevAt(b.AliasArgAbbrevs, i)) {
			return false
		}
	}
	n := max(len(a.Args), len(b.Args))
	for i := range n {
		if !a.Arg(i).Equal(b.Arg(i)) {
			return false
		}
	}
	return true
}

func abbrevAt(as []*Abbrev, i int) *Abbrev {
	if i < len(as) {
		return as[i]
	}
	return nil
}

// WithNullability returns a for a type of nullability n, where it was
// that of a type of nullability from: the abbreviation of Id? for Id, as
// a nullable use of a type parameter makes it, or Id for Id?, as !! does.
func (a *Abbrev) WithNullability(from, n bool) *Abbrev {
	if !a.Aliased() || from == n {
		return a
	}
	b := *a
	b.AliasNullable = n
	return &b
}

// Subst returns a with s applied to its aliases' type arguments.
func (a *Abbrev) Subst(s Subst) *Abbrev {
	if a.Empty() || len(s) == 0 {
		return a.OrNil()
	}
	b := *a
	if len(a.AliasArgs) > 0 {
		b.AliasArgs = make([]Arg, len(a.AliasArgs))
		for i, x := range a.AliasArgs {
			if x.V != Star {
				x.T = s.ApplyExact(x.T)
			}
			b.AliasArgs[i] = x
		}
		b.AliasArgAbbrevs = make([]*Abbrev, len(a.AliasArgAbbrevs))
		for i, x := range a.AliasArgAbbrevs {
			b.AliasArgAbbrevs[i] = x.Subst(s)
		}
	}
	if len(a.Args) > 0 {
		b.Args = make([]*Abbrev, len(a.Args))
		for i, x := range a.Args {
			b.Args[i] = x.Subst(s)
		}
	}
	return &b
}
