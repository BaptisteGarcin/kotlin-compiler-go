package check

import "github.com/barteo/kotlin-compiler-go/internal/types"

// disjointClasses reports whether class types a and b, neither an
// interface, are of classes neither of which extends the other: as in K2,
// a value of a type smart cast to the other is of both, an impossible
// intersection whose members are each's: x of En & En2 after x is En &&
// x is En2. Generic classes are judged by their classes: iUnit is String
// for an Inv<Unit>.
func (c *Checker) disjointClasses(a, b types.Type) bool {
	if a.A != nil || b.A != nil {
		a, b = allStars(a), allStars(b)
	}
	return !c.subtype(a, b) && !c.subtype(b, a)
}
