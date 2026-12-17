package check

import (
	"slices"
	"strings"
	"sync"

	"github.com/barteo/kotlin-compiler-go/internal/classfile"
	"github.com/barteo/kotlin-compiler-go/internal/types"
)

// The Java annotations that kotlinc reads nullability from but only
// warns by, under its default report levels (-Xjsr305=warn): JSR-305's
// nicknames of its type qualifier (@TypeQualifierNickname, as Spring's
// @Nullable or a project's @MyNonnull) and its defaults
// (@TypeQualifierDefault, as @ParametersAreNonnullByDefault or Spring's
// @NonNullApi on a package), androidx's RecentlyNonNull and
// RecentlyNullable, and Chromium's annotations, which
// kotlinc 2.5 reads as jSpecify's (KT-88415) but only warns by before
// Kotlin 2.7: @Nullable and @NonNull, type annotations that are on the top
// of a declaration's type, and the defaults of @NullMarked and
// @NullUnmarked. They leave a Java declaration's platform type as it
// is, and give it the nullability that kotlinc's warnings judge it by
// (types.WarnNull): RECEIVER_NULLABILITY_MISMATCH_BASED_ON_JAVA_ANNOTATIONS
// where it is nullable, TYPE_MISMATCH_BASED_ON_JAVA_ANNOTATIONS where it
// is not null, and the null checks, such as UNNECESSARY_SAFE_CALL.
// -Xnullability-annotations sets the levels of these and of the
// annotations kotlinc always reads, through the view of a Java class
// that loadJava returns (see nullannot.go).
//
// -Xjsr305 (JSR305) sets the report levels of JSR-305's nicknames and
// defaults, each of which an annotation class's @UnderMigration status
// may set too: those of level ignore are as if absent, and those of
// level strict make types as the annotations that kotlinc always reads
// (javaNullability) do, through withStrict.
//
// What an annotation class means to JSR-305 is read from its class
// file's (or Java source's) annotations, by classpath.Path.Load, which
// doesn't load it as a class: annotation classes are read while a class
// is loaded, and reading them as classes there could load that class
// again.

const (
	androidxRecentlyNonNull  = "Landroidx/annotation/RecentlyNonNull;"
	androidxRecentlyNullable = "Landroidx/annotation/RecentlyNullable;"
	chromiumNonNull          = "Lorg/chromium/build/annotations/NonNull;"
	chromiumNullable         = "Lorg/chromium/build/annotations/Nullable;"
	chromiumNullMarked       = "Lorg/chromium/build/annotations/NullMarked;"
	chromiumNullUnmarked     = "Lorg/chromium/build/annotations/NullUnmarked;"
	jsr305Nickname           = "Ljavax/annotation/meta/TypeQualifierNickname;"
	jsr305CheckForNull       = "Ljavax/annotation/CheckForNull;"
	jsr305Nullable           = "Ljavax/annotation/Nullable;"
	packageInfoClass         = "package-info"
)

// jsr305Info is what JSR-305's meta-annotations make an annotation class.
type jsr305Info struct {
	// nickname is set on a nickname of the type qualifier, and defaults
	// are the ElementType names of a default of it, nil if it isn't one.
	nickname bool
	defaults []string
	// null is the nullability of the qualifier the nickname or default
	// stands for: WarnNone for @Nonnull(when = UNKNOWN), or if it has
	// none.
	null types.WarnNull
	// jspecify is set on a default of jSpecify's kind, Chromium's
	// @NullMarked or @NullUnmarked, which leaves the uses of type
	// parameters as their arguments are.
	jspecify bool
	// level is the nickname's or default's report level under -Xjsr305
	// (see JSR305.level): ignored, it is as if absent; strict, it makes
	// types as the nullability annotations that kotlinc always reads do.
	level ReportLevel
}

// chromiumDefaults are Chromium's @NullMarked and @NullUnmarked as
// defaults for warnings: the types of a method's result and parameters,
// and of a field, aren't null in null-marked code, and are platform types
// in null-unmarked code, which an enclosing @NullMarked doesn't reach.
var chromiumDefaults = map[string]jsr305Info{
	chromiumNullMarked:   {defaults: []string{"METHOD", "PARAMETER", "FIELD"}, null: types.WarnNotNull, jspecify: true, level: LevelWarn},
	chromiumNullUnmarked: {defaults: []string{"METHOD", "PARAMETER", "FIELD"}, jspecify: true, level: LevelWarn},
}

// jsr305Cache holds what Path.Load's classes are to JSR-305: by
// annotation descriptor, and the annotations of each package, by
// internal name.
type jsr305Cache struct {
	mu   sync.Mutex
	anns map[string]jsr305Info
	pkgs map[string][]string
}

// jsr305Annotation returns what the annotation class of descriptor desc
// is to JSR-305; depth bounds the nicknames followed.
func (t *classTable) jsr305Annotation(desc string, depth int) jsr305Info {
	if t.cp == nil || !strings.HasPrefix(desc, "L") || !strings.HasSuffix(desc, ";") {
		return jsr305Info{}
	}
	if name := desc[1 : len(desc)-1]; jdkPackage(name) && !strings.HasPrefix(name, "javax/annotation/") {
		// But JSR-305's own, as @ParametersAreNonnullByDefault.
		return jsr305Info{}
	}
	c := &t.jsr305
	c.mu.Lock()
	ji, ok := c.anns[desc]
	c.mu.Unlock()
	if ok {
		return ji
	}
	name := desc[1 : len(desc)-1]
	if t.cp.Has(name) {
		if info, err := t.cp.Load(name); err == nil && info.Access&classfile.AccAnnotation != 0 {
			ji = t.readJSR305(info, depth)
		}
	}
	c.mu.Lock()
	if c.anns == nil {
		c.anns = map[string]jsr305Info{}
	}
	c.anns[desc] = ji
	c.mu.Unlock()
	return ji
}

// readJSR305 reads what annotation class info is to JSR-305.
func (t *classTable) readJSR305(info *classfile.Info, depth int) jsr305Info {
	as := slices.Concat(info.Visible, info.Invisible)
	ji := jsr305Info{nickname: slices.Contains(as, jsr305Nickname), defaults: info.QualifierDefault}
	if !ji.nickname && ji.defaults == nil {
		return jsr305Info{}
	}
	nn, n := false, false
	// The level of the qualifier a default stands for, the first of its
	// annotations that is one, as kotlinc's
	// resolveTypeQualifierDefaultAnnotation finds it.
	qualifier := levelUnset
	first := func(l ReportLevel) {
		if qualifier == levelUnset {
			qualifier = l
		}
	}
	for _, a := range as {
		switch a {
		case classfile.JSR305Nonnull:
			switch info.NonnullWhen {
			case "":
				nn = true
			case "MAYBE", "NEVER":
				n = true
			}
			first(t.jsr.level("javax.annotation.Nonnull", ""))
		case jsr305CheckForNull, jsr305Nullable:
			n = true
			first(t.jsr.level(descFQName(a), ""))
		case jsr305Nickname, "Ljavax/annotation/meta/TypeQualifierDefault;":
		default:
			// A default of a nickname's qualifier, as a default
			// annotated @MyNonnull.
			if depth < 2 && a != "L"+info.Name+";" {
				if q := t.jsr305Annotation(a, depth+1); q.nickname {
					nn, n = nn || q.null == types.WarnNotNull, n || q.null == types.WarnNullable
					first(q.level)
				}
			}
		}
	}
	ji.null = warnOf(nn, n)
	fq := descFQName("L" + info.Name + ";")
	switch {
	case ji.nickname:
		ji.level = t.jsr.level(fq, info.MigrationStatus)
	case fq == "javax.annotation.ParametersAreNonnullByDefault" || fq == "javax.annotation.ParametersAreNullableByDefault":
		// JSR-305's own defaults, which kotlinc knows by name
		// (JAVAX_DEFAULT_ANNOTATIONS): as their own level says.
		ji.level = t.jsr.level(fq, info.MigrationStatus)
	default:
		// resolveJsr305CustomState of the default, or the level of its
		// qualifier.
		if l, ok := t.jsr.customLevel(fq, info.MigrationStatus); ok {
			ji.level = l
		} else if qualifier != levelUnset {
			ji.level = qualifier
		} else {
			ji.level = t.jsr.global()
		}
	}
	return ji
}

// descFQName returns the fully qualified name of the class of descriptor
// desc, as -Xjsr305 names annotation classes: java.lang.String.
func descFQName(desc string) string {
	return strings.ReplaceAll(strings.TrimSuffix(strings.TrimPrefix(desc, "L"), ";"), "/", ".")
}

// warnOf returns the nullability that not-null and nullable qualifiers
// give a type: none with both, as conflicting annotations leave it.
func warnOf(notNull, nullable bool) types.WarnNull {
	switch {
	case notNull == nullable:
		return types.WarnNone
	case notNull:
		return types.WarnNotNull
	}
	return types.WarnNullable
}

// packageAnnotations returns the descriptors of the annotations of the
// package of class name, from its package-info class.
func (t *classTable) packageAnnotations(name string) []string {
	if t.cp == nil {
		return nil
	}
	i := strings.LastIndexByte(name, '/')
	if i < 0 {
		return nil
	}
	pkg := name[:i]
	c := &t.jsr305
	c.mu.Lock()
	as, ok := c.pkgs[pkg]
	c.mu.Unlock()
	if ok {
		return as
	}
	if pi := pkg + "/" + packageInfoClass; t.cp.Has(pi) {
		if info, err := t.loadJava(pi); err == nil {
			as = slices.Concat(info.Visible, info.Invisible)
		}
	}
	c.mu.Lock()
	if c.pkgs == nil {
		c.pkgs = map[string][]string{}
	}
	c.pkgs[pkg] = as
	c.mu.Unlock()
	return as
}

// jsr305Scope is the defaults of JSR-305's qualifier that a declaration
// is annotated with: those that apply to its members.
type jsr305Scope []jsr305Info

// jsr305Defaults returns the defaults among the annotations as, or nil.
func (t *classTable) jsr305Defaults(as []string) jsr305Scope {
	if t.defaultsDisabled() {
		// kotlinc's disabledDefaultAnnotations.
		return nil
	}
	var out jsr305Scope
	for _, a := range as {
		if ji, ok := chromiumDefaults[a]; ok {
			if slices.Contains(as, chromiumNullMarked) && slices.Contains(as, chromiumNullUnmarked) {
				// Both are as neither, as K2 reads them: the enclosing
				// declaration's decide.
				continue
			}
			out = append(out, ji)
			continue
		}
		if ji := t.jsr305Annotation(a, 0); ji.defaults != nil {
			out = append(out, ji)
		}
	}
	return out
}

// jsr305Scopes returns the defaults of the declarations around the
// members of the Java class info, the nearest first: the class's, its
// outer classes', its package's and its module's; nil if none has one. A
// method's own defaults come before them for its result and parameters.
func (t *classTable) jsr305Scopes(info *classfile.Info) []jsr305Scope {
	if t.cp == nil || jdkPackage(info.Name) {
		return nil
	}
	var scopes []jsr305Scope
	add := func(as []string) {
		if d := t.jsr305Defaults(as); d != nil {
			scopes = append(scopes, d)
		}
	}
	add(slices.Concat(info.Visible, info.Invisible))
	for k, in := 0, info.Inner; in != nil && in.Outer != "" && k < 16; k++ {
		outer, err := t.loadJava(in.Outer)
		if err != nil {
			break
		}
		add(slices.Concat(outer.Visible, outer.Invisible))
		in = outer.Inner
	}
	add(t.packageAnnotations(info.Name))
	if m := t.moduleInfo(info.Name); m != nil {
		add(slices.Concat(m.Visible, m.Invisible))
	}
	return scopes
}

// warnNull returns the nullability, for warnings, that a Java
// declaration's annotations own give its type at position pos, an
// ElementType name: METHOD for a method's result, PARAMETER or FIELD.
// See jsr305Null.
func (t *classTable) warnNull(own []string, scopes []jsr305Scope, pos string, tparam bool) types.WarnNull {
	_, warn := t.jsr305Null(own, scopes, pos, tparam)
	return warn
}

// strictNull returns the nullability that a Java declaration's JSR-305
// nicknames and defaults of report level strict give its type (see
// jsr305Null), and whether they force it to be a platform type, as
// @Nonnull(when = UNKNOWN) does (FORCE_FLEXIBILITY): one that inherits
// no nullability from the methods it overrides.
func (t *classTable) strictNull(own []string, scopes []jsr305Scope, pos string, tparam bool) (types.WarnNull, bool) {
	s, _ := t.jsr305Nulls(own, scopes, pos, tparam)
	return warnOf(s.notNull, s.nullable), s.any && !s.notNull && !s.nullable
}

// jsr305Nulls collects the qualifiers of one report level, warn or
// strict: whether any is there, and whether one is not null or nullable.
type jsr305Nulls struct{ any, notNull, nullable bool }

func (q *jsr305Nulls) add(w types.WarnNull) {
	q.any = true
	q.notNull = q.notNull || w == types.WarnNotNull
	q.nullable = q.nullable || w == types.WarnNullable
}

// jsr305Null returns the nullability that the annotations own of a Java
// declaration, and the defaults of the declarations around it, scopes,
// give its type at position pos, an ElementType name: METHOD for a
// method's result, PARAMETER or FIELD; strict for those of report level
// strict, which make its type, and warn for those kotlinc only warns by.
// A nullability annotation that kotlinc always reads (javaNullability)
// decides the type itself (enhance), and gives neither. An explicit
// qualifier of either level comes before the defaults, which come from
// the nearest of scopes that has one for pos, and one of level strict
// comes before those that warn; those of level ignore are as if absent.
// Defaults of jSpecify's kind don't make the type of a use of a type
// parameter, tparam, non-null: it is as its argument is.
func (t *classTable) jsr305Null(own []string, scopes []jsr305Scope, pos string, tparam bool) (strict, warn types.WarnNull) {
	s, w := t.jsr305Nulls(own, scopes, pos, tparam)
	if s.any {
		return warnOf(s.notNull, s.nullable), types.WarnNone
	}
	return types.WarnNone, warnOf(w.notNull, w.nullable)
}

// jsr305Nulls returns the qualifiers of report level strict and warn that
// jsr305Null judges a type by; none of level warn with one of strict.
func (t *classTable) jsr305Nulls(own []string, scopes []jsr305Scope, pos string, tparam bool) (s, w jsr305Nulls) {
	for _, a := range own {
		if _, ok := javaNullability[a]; ok || a == jsr305Unknown {
			return jsr305Nulls{}, jsr305Nulls{}
		}
		switch a {
		case androidxRecentlyNonNull, chromiumNonNull:
			w.add(types.WarnNotNull)
		case androidxRecentlyNullable, chromiumNullable:
			w.add(types.WarnNullable)
		default:
			if ji := t.jsr305Annotation(a, 0); ji.nickname && ji.level != LevelIgnore {
				if ji.level == LevelStrict {
					s.add(ji.null)
				} else {
					w.add(ji.null)
				}
			}
		}
	}
	if !s.any && !w.any {
		for _, scope := range scopes {
			found := false
			for _, ji := range scope {
				if ji.level == LevelIgnore || !slices.Contains(ji.defaults, pos) && !slices.Contains(ji.defaults, "TYPE_USE") {
					continue
				}
				found = true
				if ji.jspecify && tparam {
					continue
				}
				if ji.level == LevelStrict {
					s.add(ji.null)
				} else {
					w.add(ji.null)
				}
			}
			if found {
				break
			}
		}
	}
	if s.any {
		w = jsr305Nulls{}
	}
	return s, w
}

// jsr305Kind returns what the JSR-305 nicknames and defaults of report
// level strict among as, the annotations of a type inside a Java
// declaration's type, make it, and, with ok, what a default among them
// for TYPE_USE makes the types inside it: @NullableApi List<String> of a
// @TypeQualifierDefault(TYPE_USE) @NullableApi is a List<String?>?, as in
// K2. A qualifier of @Nonnull(when = UNKNOWN) keeps a platform type.
func (t *classTable) jsr305Kind(as []string) (kind, def nullKind, ok bool) {
	var own, defs jsr305Nulls
	for _, a := range as {
		if a == jsr305Unknown {
			return nullUnspecified, nullNone, false
		}
		ji := t.jsr305Annotation(a, 0)
		if ji.level != LevelStrict {
			continue
		}
		switch {
		case ji.nickname:
			own.add(ji.null)
		case slices.Contains(ji.defaults, "TYPE_USE"):
			own.add(ji.null)
			defs.add(ji.null)
		}
	}
	return jsr305NullKind(own), jsr305NullKind(defs), defs.any
}

// jsr305NullKind returns the nullKind of the qualifiers q: a platform type
// for those that say neither, as @Nonnull(when = UNKNOWN), or conflict.
func jsr305NullKind(q jsr305Nulls) nullKind {
	switch {
	case !q.any:
		return nullNone
	case q.notNull && !q.nullable:
		return nullNotNull
	case q.nullable && !q.notNull:
		return nullNullable
	}
	return nullUnspecified
}

// strictTypeUseDefault returns what the defaults of JSR-305 of report
// level strict for TYPE_USE make the types inside a Java declaration's
// type: those among top, the annotations on the top of the type, or else
// those of the nearest of scopes with a default for TYPE_USE, of any
// level. An annotation kotlinc always reads on the top of the type
// doesn't stop them, as K2 reads the defaults apart from it.
func (t *classTable) strictTypeUseDefault(top []string, scopes []jsr305Scope) nullKind {
	if _, d, ok := t.jsr305Kind(top); ok {
		return d
	}
	for _, scope := range scopes {
		var q jsr305Nulls
		found := false
		for _, ji := range scope {
			if ji.level == LevelIgnore || !slices.Contains(ji.defaults, "TYPE_USE") {
				continue
			}
			found = true
			if ji.level == LevelStrict {
				q.add(ji.null)
			}
		}
		if found {
			return jsr305NullKind(q)
		}
	}
	return nullNone
}

// warnAsArg reports whether a use of a type parameter in a Java
// declaration, at position pos with annotations own (see warnNull), is,
// for warnings, as its type argument is: no annotation says its
// nullability, and the nearest of scopes with a default for pos is
// null-marked code of jSpecify's kind, Chromium's @NullMarked.
func (t *classTable) warnAsArg(own []string, scopes []jsr305Scope, pos string) bool {
	for _, a := range own {
		if _, ok := javaNullability[a]; ok {
			return false
		}
		switch a {
		case androidxRecentlyNonNull, chromiumNonNull, androidxRecentlyNullable, chromiumNullable:
			return false
		}
		if ji := t.jsr305Annotation(a, 0); a == jsr305Unknown || ji.nickname && ji.level != LevelIgnore {
			return false
		}
	}
	for _, scope := range scopes {
		found, marked, unmarked := false, false, false
		for _, ji := range scope {
			if ji.level != LevelIgnore && (slices.Contains(ji.defaults, pos) || slices.Contains(ji.defaults, "TYPE_USE")) {
				found = true
				marked = marked || ji.jspecify && ji.null == types.WarnNotNull
				unmarked = unmarked || !ji.jspecify || ji.null != types.WarnNotNull || ji.level == LevelStrict
			}
		}
		if found {
			return marked && !unmarked
		}
	}
	return false
}

// warnElems returns the type, for warnings, of Java parameter j of type
// t with nullability w for warnings, if code null-marked by annotations
// kotlinc only warns by (warnAsArg) makes its type arguments or elements
// not null, and no type annotation inside it, among nulls, says
// otherwise: Array<String>? of a String @Nullable [] there; sig says
// which of its arguments are written ? (see keepForcedStars). It returns
// nil if that changes nothing inside t.
func (t *classTable) warnElems(pt types.Type, w types.WarnNull, nulls []classfile.TypeNull, j int, scopes []jsr305Scope, sig *sigStar) *types.Type {
	return t.warnElemsAt(pt, w, nulls, classfile.TargetParam, j, scopes, sig)
}

// warnElemsAt is warnElems of the type of target, a parameter j or the
// result, whose type annotations are among nulls.
func (t *classTable) warnElemsAt(pt types.Type, w types.WarnNull, nulls []classfile.TypeNull, target byte, j int, scopes []jsr305Scope, sig *sigStar) *types.Type {
	if pt.K != types.Class || pt.A == nil || pt.IsFunc() {
		return nil
	}
	// In code null-marked for warnings, the types inside it no
	// annotation is on are not null; elsewhere only a type annotation
	// kotlinc warns by inside it, as the warn-level @Nullable of a type
	// argument, gives them their nullability for warnings, with those it
	// always reads beside it, a List<@WarnNullable List<@Nullable
	// String>> (errorArgumentOfWarningAfter.kt).
	marked := t.warnAsArg(nil, scopes, "PARAMETER")
	u := typeUse{marked: marked}
	warned := false
	for _, n := range nulls {
		if n.Target == target && n.Index == j && len(n.Path) > 0 && t.nullabilityDesc(n.Desc) {
			d := warnTypeNullDesc(n.Desc)
			if d == "" {
				return nil // one this doesn't read inside types
			}
			warned = warned || d != n.Desc
			u.add(n.Path, d, false)
		}
	}
	if !marked && !warned {
		return nil
	}
	e := t.keepForcedStars(pt, u.apply(pt, nil, true), sig)
	if e.A == pt.A {
		return nil
	}
	switch w {
	case types.WarnNullable:
		e = e.Nullable()
	case types.WarnNotNull:
		// A Java collection is still both the mutable collection and
		// the read-only one (types.Type.F).
		f := javaCollection(e) && e.P
		e = e.NonNull()
		e.F = e.F || f
	default:
		return nil
	}
	return &e
}

// keepForcedStars returns e, Java type pt as warnElems enhances it, with
// the arguments of pt that its signature writes ?, as sig says (see
// sigStars), and that are stars forced flexible, out B! (see
// forcedStars), as they are: null-marked code's default doesn't make
// them non-null, as K2's types for warnings keep them.
func (t *classTable) keepForcedStars(pt, e types.Type, sig *sigStar) types.Type {
	if sig == nil || pt.K != types.Class || pt.A == nil || e.K != types.Class || e.A == nil || e.A.Len() != pt.A.Len() || len(sig.args) != pt.A.Len() {
		return e
	}
	var forced [][]string
	if t.cp != nil {
		if info, err := t.cp.Load(pt.C.Name); err == nil && info.Kotlin == nil {
			forced = info.BoundAnnotations
		}
	}
	args := slices.Clone(e.A.List)
	changed := false
	for i, a := range pt.A.List {
		switch {
		case sig.args[i] == nil:
		case sig.args[i].star:
			if a.V == types.Out && a.T.P && i < len(forced) && forcesFlexibility(forced[i]) && args[i] != a {
				args[i], changed = a, true
			}
		case a.V != types.Star:
			if n := t.keepForcedStars(a.T, args[i].T, sig.args[i]); n != args[i].T {
				args[i].T, changed = n, true
			}
		}
	}
	if !changed {
		return e
	}
	e.A = types.MakeArgs(args)
	if slices.Equal(e.A.List, pt.A.List) {
		e.A = pt.A
	}
	return e
}

// sigStar is a type of a Java generic signature, as far as which of its
// type arguments, and theirs, are written ?: star is set on a ?, and
// args are a class type's arguments, nil for one it doesn't follow.
type sigStar struct {
	star bool
	args []*sigStar
}

// sigStars returns the sigStar of parameter j of a method of generic
// signature sig, or nil if sig doesn't have n parameters or has a type
// it doesn't follow.
func sigStars(sig string, j, n int) *sigStar {
	i := 0
	if strings.HasPrefix(sig, "<") {
		depth := 0
		for ; i < len(sig); i++ {
			if sig[i] == '<' {
				depth++
			} else if sig[i] == '>' {
				if depth--; depth == 0 {
					i++
					break
				}
			}
		}
	}
	if i >= len(sig) || sig[i] != '(' {
		return nil
	}
	i++
	var params []*sigStar
	for i < len(sig) && sig[i] != ')' {
		var st *sigStar
		var ok bool
		if st, i, ok = sigStarType(sig, i); !ok {
			return nil
		}
		params = append(params, st)
	}
	if len(params) != n || j >= n {
		return nil
	}
	return params[j]
}

// sigRetStars returns the sigStar of the result type of a method of
// generic signature sig, or nil if it has a type sigStarType doesn't
// follow.
func sigRetStars(sig string) *sigStar {
	i := strings.IndexByte(sig, ')')
	if i < 0 {
		return nil
	}
	st, _, ok := sigStarType(sig, i+1)
	if !ok {
		return nil
	}
	return st
}

// sigStarType reads the type of a generic signature at s[i:], returning
// its sigStar and where it ends.
func sigStarType(s string, i int) (*sigStar, int, bool) {
	if i >= len(s) {
		return nil, i, false
	}
	switch s[i] {
	case 'B', 'C', 'D', 'F', 'I', 'J', 'S', 'Z', 'V':
		return nil, i + 1, true
	case '[':
		_, i, ok := sigStarType(s, i+1)
		return nil, i, ok
	case 'T':
		k := strings.IndexByte(s[i:], ';')
		if k < 0 {
			return nil, i, false
		}
		return nil, i + k + 1, true
	case 'L':
		st := &sigStar{}
		for i++; i < len(s) && s[i] != '<' && s[i] != ';'; i++ {
			if s[i] == '.' {
				return nil, i, false // an inner class of a generic one
			}
		}
		if i < len(s) && s[i] == '<' {
			for i++; i < len(s) && s[i] != '>'; {
				switch s[i] {
				case '*':
					st.args = append(st.args, &sigStar{star: true})
					i++
				case '+', '-':
					_, k, ok := sigStarType(s, i+1)
					if !ok {
						return nil, k, false
					}
					st.args, i = append(st.args, nil), k
				default:
					a, k, ok := sigStarType(s, i)
					if !ok {
						return nil, k, false
					}
					st.args, i = append(st.args, a), k
				}
			}
			i++ // >
			if i < len(s) && s[i] == '.' {
				return nil, i, false
			}
		}
		if i >= len(s) || s[i] != ';' {
			return nil, i, false
		}
		return st, i + 1, true
	}
	return nil, i, false
}

// warnTypeNullDesc returns the descriptor of the nullability annotation
// that kotlinc always reads which makes a type as the annotation of
// descriptor d inside a parameter's type does for warnings (warnElems):
// Chromium's, and jSpecify's at warn, which jspecifyView makes Chromium's,
// as the JetBrains annotations, and jSpecify's @NullnessUnspecified, a
// platform type, as itself; or d, one kotlinc always reads. It returns
// "" for one that says nothing of nullability inside a type.
func warnTypeNullDesc(d string) string {
	switch d {
	case chromiumNullable:
		return javaNullableDesc
	case chromiumNonNull:
		return "Lorg/jetbrains/annotations/NotNull;"
	case jsr305Unknown:
		return "Lorg/jspecify/annotations/NullnessUnspecified;"
	}
	if _, ok := javaNullability[d]; ok || javaUnspecified[d] {
		return d
	}
	return ""
}

// nullabilityDesc reports whether the annotation of descriptor d says a
// type's nullability: one kotlinc always reads, jSpecify's
// @NullnessUnspecified, one of those it only warns by, or a JSR-305
// nickname or default that isn't ignored.
func (t *classTable) nullabilityDesc(d string) bool {
	if _, ok := javaNullability[d]; ok || javaUnspecified[d] {
		return true
	}
	switch d {
	case androidxRecentlyNonNull, androidxRecentlyNullable, chromiumNonNull, chromiumNullable, jsr305Unknown:
		return true
	}
	ji := t.jsr305Annotation(d, 0)
	return (ji.nickname || ji.defaults != nil) && ji.level != LevelIgnore
}

// agreeWithOverridden keeps the nullability, for warnings, of the result
// and parameters of Java method f, of member m of class info, only where
// the methods it overrides have the same: kotlinc merges an override's
// nullability with theirs, and where they differ, as where one is
// annotated as not null and the other as nullable or not at all, or one
// is a JDK class's, the outcome isn't certain.
func (t *classTable) agreeWithOverridden(f *types.FunSym, m classfile.Member, info *classfile.Info) {
	if f.Static || m.Name == "<init>" || m.Access&classfile.AccPrivate != 0 {
		return
	}
	n := descParams(m.Desc)
	seen := map[string]bool{}
	queue := append([]string{info.Super}, info.Interfaces...)
	for k := 0; k < len(queue) && k < 64; k++ {
		name := queue[k]
		if name == "" || seen[name] {
			continue
		}
		seen[name] = true
		s, err := t.loadJava(name)
		if err != nil {
			continue
		}
		queue = append(append(queue, s.Super), s.Interfaces...)
		var scopes []jsr305Scope
		for _, m2 := range s.Methods {
			if m2.Name != m.Name || m2.Access&(classfile.AccStatic|classfile.AccPrivate|classfile.AccSynthetic|classfile.AccBridge) != 0 || descParams(m2.Desc) != n {
				continue
			}
			if jdkPackage(name) {
				f.WarnRet = types.WarnNone
				for _, p := range f.Params {
					p.WarnNull = types.WarnNone
				}
				return
			}
			if scopes == nil {
				scopes = t.jsr305Scopes(s)
			}
			own := scopes
			if d := t.jsr305Defaults(m2.Annotations); d != nil {
				own = append([]jsr305Scope{d}, scopes...)
			}
			if as := retWarnAnnotations(m2, f.Ret); f.WarnRet != types.WarnNone && t.saysNullability(as, own) && t.warnNull(as, own, "METHOD", f.Ret.IsParam()) != f.WarnRet {
				f.WarnRet = types.WarnNone
			}
			off := n - len(m2.ParamAnnotations)
			for j, p := range f.Params {
				if p.WarnNull == types.WarnNone {
					continue
				}
				if as := paramWarnAnnotations(m2, j, off, p.Type); t.saysNullability(as, own) && t.warnNull(as, own, "PARAMETER", p.Type.IsParam()) != p.WarnNull {
					p.WarnNull = types.WarnNone
				}
			}
		}
	}
}

// saysNullability reports whether an overridden method's result or
// parameter, of annotations as in scopes, the defaults around it, has
// nullability for kotlinc's override merge to take: an annotation that
// says it, or a default. One that has none, written without annotations
// in a class without defaults, leaves the override's own, as kotlinc
// takes nothing from it.
func (t *classTable) saysNullability(as []string, scopes []jsr305Scope) bool {
	return len(scopes) > 0 || slices.ContainsFunc(as, t.nullabilityDesc)
}

// warnAnnotations returns the annotations that give a Java declaration's
// type t its nullability for warnings: decl, its declaration annotations,
// and those of the type annotations top on the top of its type that are
// Chromium's. A Java source's Chromium annotation among decl, which is a
// type annotation only, is on an array's elements rather than the array.
func warnAnnotations(decl, top []string, t types.Type) []string {
	array := arrayDepth(t) > 0
	var out []string
	for _, a := range decl {
		if !array || a != chromiumNonNull && a != chromiumNullable {
			out = append(out, a)
		}
	}
	for _, a := range top {
		// jsr305Unknown is jSpecify's @NullnessUnspecified at report
		// level warn (jspecifyView). Of the others, JSR-305's nicknames
		// and defaults that are type annotations only, as Spring's
		// @NullableApi, which javac writes on the type alone; those that
		// kotlinc always reads are among the declaration's already.
		if _, ok := javaNullability[a]; !ok && !javaUnspecified[a] && !slices.Contains(out, a) {
			out = append(out, a)
		}
	}
	return out
}

// jsr305Unknown stands for JSR-305's @Nonnull(when = UNKNOWN) among the
// annotations that give a type its nullability for warnings, which
// classfile.Nullability leaves out: as an annotation that kotlinc always
// reads (FORCE_FLEXIBILITY), it keeps the type a platform type, whatever
// the defaults around it say.
const jsr305Unknown = "L!jsr305/Unknown;"

// withUnknown returns as with jsr305Unknown if when, the when element of
// the declaration's @Nonnull, is UNKNOWN.
func withUnknown(as []string, when string) []string {
	if when == "UNKNOWN" {
		return append(slices.Clip(as), jsr305Unknown)
	}
	return as
}

// retWarnAnnotations returns the annotations of the result, of type t, of
// Java method m that give it its nullability for warnings.
func retWarnAnnotations(m classfile.Member, t types.Type) []string {
	return withUnknown(warnAnnotations(classfile.Nullability(m.Annotations, m.When), topTypeNulls(m.TypeNulls, classfile.TargetReturn, 0), t), m.When)
}

// paramWarnAnnotations returns the annotations of parameter j, of type t,
// of Java method m, whose m.ParamAnnotations are those of its parameters
// from off, that give it its nullability for warnings.
func paramWarnAnnotations(m classfile.Member, j, off int, t types.Type) []string {
	var decl []string
	when := ""
	if i := j - off; i >= 0 && i < len(m.ParamAnnotations) {
		when = paramWhen(m, i)
		decl = classfile.Nullability(m.ParamAnnotations[i], when)
	}
	return withUnknown(warnAnnotations(decl, topTypeNulls(m.TypeNulls, classfile.TargetParam, j), t), when)
}

// descParams returns the number of parameters of method descriptor desc.
func descParams(desc string) int {
	n := 0
	for i := 1; i < len(desc) && desc[i] != ')'; i++ {
		for desc[i] == '[' {
			i++
		}
		if desc[i] == 'L' {
			for i < len(desc) && desc[i] != ';' {
				i++
			}
		}
		n++
	}
	return n
}
