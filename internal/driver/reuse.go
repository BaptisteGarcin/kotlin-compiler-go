package driver

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/barteo/kotlin-compiler-go/internal/classpath"
	"github.com/barteo/kotlin-compiler-go/internal/lower"
	"github.com/barteo/kotlin-compiler-go/internal/syntax"
	"github.com/barteo/kotlin-compiler-go/psi"
)

// Compiling a module again. Most compiles of a module follow an edit of
// a function's body. What the class files of a file say depends on its
// own text, on what the other files declare and on the bodies of their
// inline functions, not on their other bodies. So a compile with the
// last one's options, files, Java sources and class path, whose changed
// files declare what they did (lower.SignatureHash) and no inline
// function, checks and generates only those, and writes the other files'
// classes as the last compile did, with their warnings.
//
// The files that declare inline functions or annotation classes are
// checked besides, as code generation copies the bodies of the ones and
// the default values of the others, but not generated. Every file is
// parsed, and has its declarations resolved.
//
// A reused compile that fails as one alone may not, in a file that
// didn't change or in code generation, is done again whole.

// maxCompiled is how many modules' last compiles Libraries keeps, and
// maxCompiledSize the size of the classes of the largest it keeps.
const (
	maxCompiled     = 4
	maxCompiledSize = 64 << 20
)

// compiled is a compile that succeeded, for the next one of its module.
type compiled struct {
	key   string // see compileKey
	srcs  []string
	files []compiledFile
}

// compiledFile is what a compile made of a file.
type compiledFile struct {
	classes  []classFile // their paths are the classes' internal names
	facade   bool        // its facade is among classes
	warnings []*syntax.Error
}

// reusable reports whether compiles with opts may reuse an earlier
// one's: not with the plugins and modes whose code for a file depends
// on more of the others than their declarations.
func reusable(opts Options) bool {
	return opts.Libraries != nil && !opts.Compose && !opts.Metro && !opts.MultiPlatform && len(opts.Fragments) == 0 &&
		len(opts.ModulePath) == 0 && len(opts.AddModules) == 0 && opts.Lost == nil
}

// compileKey returns what identifies a compile of the sources paths and
// javaPaths with opts but for the Kotlin sources' text: the options, the
// paths, the Java sources' text, and the files of the class path with
// their sizes and modification times. It returns "" if they can't all
// be read.
func compileKey(opts Options, paths, javaPaths []string) string {
	var b strings.Builder
	o := opts
	o.OutDir, o.Jobs, o.Timing, o.Libraries = "", 0, nil, nil
	jdk := opts.JDKHome
	if jdk == "" && !opts.NoJDK {
		jdk, _ = classpath.FindJDK()
	}
	fmt.Fprintf(&b, "%+v\njdk=%q\n%q\n", o, jdk, paths)
	stamp := func(path string, fi fs.FileInfo) {
		fmt.Fprintf(&b, "%q %d %d\n", path, fi.Size(), fi.ModTime().UnixNano())
	}
	if jdk != "" {
		fi, err := os.Stat(filepath.Join(jdk, "lib", "modules"))
		if err != nil {
			return ""
		}
		stamp(jdk, fi)
	}
	for _, e := range slices.Concat(opts.ClassPath, opts.FriendPaths) {
		fi, err := os.Stat(e)
		if err != nil {
			fmt.Fprintf(&b, "%q missing\n", e)
			continue
		}
		if !fi.IsDir() {
			stamp(e, fi)
			continue
		}
		err = filepath.WalkDir(e, func(p string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() {
				return err
			}
			fi, err := os.Stat(p)
			if err == nil {
				stamp(p, fi)
			}
			return err
		})
		if err != nil {
			return ""
		}
	}
	for _, p := range javaPaths {
		src, err := os.ReadFile(p)
		if err != nil {
			return ""
		}
		fmt.Fprintf(&b, "%q %q\n", p, src)
	}
	return b.String()
}

// reuse is how a compile reuses the last one of its module.
type reuse struct {
	last    *compiled
	changed []bool // the files to generate; the others' classes are last's
	// check are the files to check: the changed ones and those that
	// declare what code generation copies (see copied).
	check map[*syntax.File]bool
}

// reuse returns how the compile of files, parsed from srcs, reuses the
// last one with key, or nil if there is none or it must be whole.
func (ls *Libraries) reuse(key string, files []*syntax.File, srcs []string) *reuse {
	last := ls.compiledOf(key)
	if last == nil || len(last.srcs) != len(srcs) {
		return nil
	}
	r := &reuse{last: last, changed: make([]bool, len(files)), check: map[*syntax.File]bool{}}
	for i, f := range files {
		inline, annotation := copied(f.Decls)
		if srcs[i] != last.srcs[i] {
			if inline || !sameDeclarations(f.Path, last.srcs[i], srcs[i]) {
				return nil
			}
			r.changed[i] = true
		}
		if r.changed[i] || inline || annotation {
			r.check[f] = true
		}
	}
	return r
}

// sameDeclarations reports whether two texts of a file differ only in
// what the check of the other files doesn't read.
func sameDeclarations(path, a, b string) bool {
	x, y := psi.Parse(path, a), psi.Parse(path, b)
	return len(x.Diagnostics()) == 0 && len(y.Diagnostics()) == 0 && lower.SignatureHash(x) == lower.SignatureHash(y)
}

// copied reports whether a declaration of ds, or of a class among them,
// is an inline function or has an inline accessor, whose body and the
// numbers of its lines calls of it copy, and whether one is an annotation
// class, whose default values its instances' classes copy.
func copied(ds []syntax.Decl) (inline, annotation bool) {
	fun := func(d *syntax.FunDecl) bool { return d != nil && d.Inline }
	members := func(ds []syntax.Decl) {
		i, a := copied(ds)
		inline, annotation = inline || i, annotation || a
	}
	for _, d := range ds {
		switch d := d.(type) {
		case *syntax.FunDecl:
			inline = inline || fun(d)
		case *syntax.PropDecl:
			inline = inline || d.Inline || d.InlineGetter || d.InlineSetter || fun(d.Getter) || fun(d.Setter)
		case *syntax.ClassDecl:
			annotation = annotation || d.Annotation
			members(d.Members)
			for _, e := range d.Entries {
				if e.Body != nil {
					members(e.Body.Members)
				}
			}
		}
	}
	return inline, annotation
}

// compiledOf returns the last compile kept with key, or nil. ls may be
// nil.
func (ls *Libraries) compiledOf(key string) *compiled {
	if ls == nil || key == "" {
		return nil
	}
	ls.mu.Lock()
	defer ls.mu.Unlock()
	for _, c := range ls.compiled {
		if c.key == key {
			return c
		}
	}
	return nil
}

// errWhole is the error of a compile that reused the last one and must be
// done again whole.
var errWhole = errors.New("compile again whole")

// failed reports whether one of errs, a compile's, may come of reusing r:
// it is in a file that didn't change. r may be nil.
func (r *reuse) failed(files []*syntax.File, errs []*syntax.Error) bool {
	if r == nil {
		return false
	}
	changed := map[string]bool{}
	for i, f := range files {
		changed[f.Path] = r.changed[i]
	}
	return slices.ContainsFunc(errs, func(e *syntax.Error) bool { return !e.IsWarning() && !changed[e.File] })
}

// forget drops the last compile kept with key.
func (ls *Libraries) forget(key string) {
	ls.mu.Lock()
	defer ls.mu.Unlock()
	ls.compiled = slices.DeleteFunc(ls.compiled, func(c *compiled) bool { return c.key == key })
}

// setCompiled keeps c in place of the last compile with its key.
func (ls *Libraries) setCompiled(c *compiled) {
	size := 0
	for _, f := range c.files {
		for _, cl := range f.classes {
			size += len(cl.data)
		}
	}
	ls.mu.Lock()
	defer ls.mu.Unlock()
	ls.compiled = slices.DeleteFunc(ls.compiled, func(o *compiled) bool { return o.key == c.key })
	if size > maxCompiledSize {
		return
	}
	if len(ls.compiled) >= maxCompiled {
		ls.compiled = slices.Delete(ls.compiled, 0, len(ls.compiled)-maxCompiled+1)
	}
	ls.compiled = append(ls.compiled, c)
}

// fileWarnings returns the warnings of a compile of files by file; ok is
// false if one isn't a file's.
func fileWarnings(files []*syntax.File, warnings []*syntax.Error) (by [][]*syntax.Error, ok bool) {
	index := make(map[string]int, len(files))
	for i, f := range files {
		index[f.Path] = i
	}
	by = make([][]*syntax.Error, len(files))
	for _, w := range warnings {
		i, ok := index[w.File]
		if !ok {
			return nil, false
		}
		by[i] = append(by[i], w)
	}
	return by, len(index) == len(files)
}

// addWarnings returns the warnings of a compile of files that r reuses
// the last one for: the last one's of the files not generated, checked
// again for their inline functions or not at all, and those of warnings
// of the others.
func (r *reuse) addWarnings(files []*syntax.File, warnings []*syntax.Error) []*syntax.Error {
	kept := map[string]bool{}
	for i, f := range files {
		kept[f.Path] = !r.changed[i]
	}
	by := map[string][]*syntax.Error{}
	var out, others []*syntax.Error
	for _, w := range warnings {
		if k, ok := kept[w.File]; !ok {
			others = append(others, w)
		} else if !k {
			by[w.File] = append(by[w.File], w)
		}
	}
	for i, f := range files {
		if r.changed[i] {
			out = append(out, by[f.Path]...)
		} else {
			out = append(out, r.last.files[i].warnings...)
		}
	}
	return append(out, others...)
}
