package check

// Fragment is a fragment (source set) of a multiplatform module, as
// kotlinc's -Xfragments: common, jvm and the like. Each fragment refines
// those Refines names, whose declarations it sees; the module's platform
// compilation is of all of them.
type Fragment struct {
	Name string
	// Paths are the fragment's source files, as cleaned paths.
	Paths []string
	// Refines names the fragments it refines directly.
	Refines []string
	// Rest is set on the fragment of the files no other fragment has.
	Rest bool
}
