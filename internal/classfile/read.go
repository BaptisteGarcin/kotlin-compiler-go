package classfile

import (
	"encoding/binary"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"unicode/utf16"
	"unicode/utf8"
)

// Access flags read from class files, in addition to those used for writing.
const (
	AccProtected = 0x0004
	AccBridge    = 0x0040
	AccVarargs   = 0x0080
	AccInterface = 0x0200
	AccAbstract  = 0x0400
	AccSynthetic = 0x1000
)

// Info is the part of a class file the compiler needs to call into the
// class: its supertypes and the signatures of its fields and methods.
// Method bodies and most attributes are skipped.
type Info struct {
	Access     uint16
	Name       string // internal name, e.g. java/lang/StringBuilder
	Super      string // "" for java/lang/Object and module-info
	Interfaces []string
	Sig        string // generic signature, or "" if the class has none
	Fields     []Member
	Methods    []Member
	Kotlin     *KotlinMeta // the @kotlin.Metadata annotation, or nil
	// Retention is the value of an annotation class's
	// @java.lang.annotation.Retention: RUNTIME, CLASS or SOURCE, or ""
	// without one (CLASS).
	Retention string
	// Repeatable is the container class of a repeatable annotation
	// class, the value of its @java.lang.annotation.Repeatable, or "".
	Repeatable string
	// SerialWith is the serializer class of a class annotated
	// @kotlinx.serialization.Serializable(with = S::class), or "".
	SerialWith string
	// NonnullWhen is the when element of an annotation class's own
	// JSR-305 @javax.annotation.Nonnull, as Member.When has it, and
	// QualifierDefault the ElementType names of its
	// @javax.annotation.meta.TypeQualifierDefault, or nil without one:
	// what a nickname or a default of the qualifier means (see the
	// checker's jsr305.go).
	NonnullWhen      string
	QualifierDefault []string
	// MigrationStatus is the status of an annotation class's
	// @kotlin.annotations.jvm.UnderMigration (IGNORE, WARN or STRICT),
	// "" without one: the report level of a JSR-305 nickname or default
	// that -Xjsr305's under-migration level doesn't set.
	MigrationStatus string
	// KotlinTargets are the values of @kotlin.annotation.Target
	// (AnnotationTarget names), and JavaTargets those of
	// @java.lang.annotation.Target (ElementType names).
	KotlinTargets, JavaTargets []string
	// Inner is the class's own entry of its InnerClasses attribute, if
	// it is a nested class: its outer class and its access as declared.
	Inner *InnerClass
	// Invisible are the descriptors of the class's annotations that are
	// kept in its class file only, such as @RestrictsSuspension, and
	// Visible those of the others but @Metadata and the annotations of
	// annotation classes this records otherwise.
	Invisible, Visible []string
	// AnnotationValues are the arguments of a Java source class's
	// annotations that have any, as javasrc computes them (a class
	// file's aren't read here: see ParseAnnotated).
	AnnotationValues []Annotation
	// StabilityInferred is the parameters argument of the class's
	// @androidx.compose.runtime.internal.StabilityInferred, which
	// Compose's compiler plugin writes, or -1 without one.
	StabilityInferred int
	// DebugMetadata holds the arguments of the @DebugMetadata of a
	// coroutine's continuation class, as strings, by name.
	DebugMetadata map[string][]string
	// Deprecated is the class's deprecation, or nil.
	Deprecated *Deprecation
	// Since is what the class's @SinceKotlin, @WasExperimental and
	// @DeprecatedSinceKotlin say, or nil, as Member's.
	Since *KotlinSince
	// OptInLevel is the level of an annotation class's @RequiresOptIn,
	// ERROR or WARNING, or "" if it isn't an opt-in requirement marker.
	OptInLevel string
	// SubclassOptIn are the internal names of the markers of the class's
	// @SubclassOptInRequired, which inheriting from it needs opt-in to.
	SubclassOptIn []string
	// PurelyImplements is the argument of the class's
	// @kotlin.jvm.PurelyImplements, the qualified name of the Kotlin
	// collection type it implements with its type arguments as they are,
	// or "".
	PurelyImplements string
	// Unresolved has, if a supertype a Java source class wrote doesn't
	// resolve, an entry per written supertype in order: the simple name of
	// one that doesn't, "" for one that does. Super and Interfaces have
	// java/lang/Object in place of the unresolved ones.
	Unresolved []string
	// Sealed is set on a sealed Java class or interface: one with a
	// PermittedSubclasses attribute, whose classes are Permitted.
	Sealed    bool
	Permitted []string
	// RecordComponents are the names of a Java record's components, from
	// its Record attribute.
	RecordComponents []string
	// BoundAnnotations are the descriptors of the type annotations on the
	// class's type parameters' bounds, at the top of a bound's type, by
	// type parameter, or nil if there are none: T extends @NotNull Object.
	// Those on a type parameter itself, <@NotNull T>, are among them.
	BoundAnnotations [][]string
	// TypeNulls are the nullability type annotations of its supertypes.
	TypeNulls []TypeNull
	// NullMarked is what jSpecify's annotations of the class make its
	// code (see NullMarkedOf): its own, not its outer classes' or its
	// package's.
	NullMarked int8
}

// InnerClass is an entry of the InnerClasses attribute.
type InnerClass struct {
	Outer  string // "" for a local or anonymous class
	Access uint16
}

// KotlinMeta holds the arguments of a class's @kotlin.Metadata annotation,
// which describes the class's Kotlin declarations. Package kmeta decodes D1
// and D2.
type KotlinMeta struct {
	K  int   // kind: 1 class, 2 file facade, 3 synthetic class, 4 multi-file facade, 5 multi-file part
	MV []int // metadata version
	// D1 holds the protobuf messages, encoded as strings: their bytes in
	// modified UTF-8, as the class file has them, which kmeta.Bytes
	// decodes straight to the messages' bytes.
	D1 [][]byte
	D2 []string // strings the message refers to
	XS string   // multi-file part: the facade's internal name
	PN string   // package name, if it differs from the JVM package
	XI int      // extra flags
	// KWritten is set when k is written, not taken as its default 1.
	KWritten bool
}

// Member is a field or method.
type Member struct {
	Access uint16
	Name   string
	Desc   string
	Sig    string // generic signature, or "" if it uses no generic types
	// LowPriority is set on a method annotated
	// @kotlin.internal.LowPriorityInOverloadResolution, which calls
	// choose only if no other function fits.
	LowPriority bool
	// Hidden is set on a method annotated @Deprecated(level = HIDDEN) or
	// @DeprecatedSinceKotlin(hiddenSince = ...), which calls can't choose.
	// Deprecated has its level, raised by @DeprecatedSinceKotlin.
	Hidden bool
	// Constant is a field's ConstantValue: an int32, int64, float32,
	// float64 or string, or nil.
	Constant any
	// MaybeConstant is set by javasrc on a static final field of a Java
	// source without a Constant only because its initializer reads a
	// Kotlin class's field: kotlinc may find it constant.
	MaybeConstant bool
	// KotlinReads are, with MaybeConstant, the Kotlin classes' fields
	// that the initializer reads, as Class.field of the class's internal
	// name.
	KotlinReads []string
	// Default is an annotation method's AnnotationDefault, or nil.
	Default *ElementValue
	// Annotations are the descriptors of the member's annotations, kept
	// in its class file or visible at run time.
	Annotations []string
	// ParamAnnotations are the descriptors of a method's parameters'
	// annotations, by parameter, or nil if it has none. javac leaves
	// out synthetic parameters, so there may be fewer than its
	// descriptor has.
	ParamAnnotations [][]string
	// When is the when element of the member's JSR-305 @Nonnull, by
	// which kotlinc reads it (Nullability), if it has one other than
	// ALWAYS, its default: the name of a javax.annotation.meta.When
	// constant, or "?" for another value. ParamWhen are its parameters',
	// by parameter as ParamAnnotations, or nil if none has one.
	When      string
	ParamWhen []string
	// Deprecated is the member's deprecation, or nil.
	Deprecated *Deprecation
	// Since is what its @SinceKotlin, @WasExperimental and
	// @DeprecatedSinceKotlin say, or nil if it has none of them:
	// Deprecated and Hidden are as they make them at DefaultAPIVersion,
	// and DeprecationAt gives them at another.
	Since *KotlinSince
	// BoundAnnotations are, for a generic method, as Info's for a class,
	// the descriptors of the type annotations on its type parameters'
	// bounds, and on its type parameters themselves.
	BoundAnnotations [][]string
	// TypeNulls are the nullability type annotations of the types in its
	// signature, other than its type parameters' bounds.
	TypeNulls []TypeNull
	// NullMarked is what jSpecify's annotations of a method make its code
	// (see NullMarkedOf); 0 for a field, which takes its class's.
	NullMarked int8
	// Throws are a method's Exceptions, the checked exceptions it
	// declares, by internal name.
	Throws []string
	// ParamNames are, for a method of a Java source, its parameters'
	// names, as written (javasrc sets them).
	ParamNames []string
}

// Deprecation is the deprecation of a class or member: the message and
// level of its @kotlin.Deprecated, or Java's, by its @java.lang.Deprecated
// or Deprecated attribute, which kotlinc reports as "Deprecated in Java".
type Deprecation struct {
	Message string
	Level   string // WARNING, ERROR or HIDDEN
	// Java is set on Java's deprecation: kotlinc also marks a deprecated
	// Kotlin property's accessors so, whose @Deprecated is elsewhere.
	Java bool
	// Since is set on the deprecation, of level HIDDEN, of a declaration
	// whose @SinceKotlin version the API version doesn't reach: the
	// version, which kotlinc's API_NOT_AVAILABLE names.
	Since string
}

// javaDeprecation is the deprecation of a Java class or member.
func javaDeprecation(d *Deprecation) *Deprecation {
	if d != nil {
		return d
	}
	return &Deprecation{Message: "Deprecated in Java", Level: "WARNING", Java: true}
}

// KotlinSince is what a declaration's @SinceKotlin, @WasExperimental
// and @DeprecatedSinceKotlin say: the Kotlin version since which it is
// available, "" if it has none, and the versions since which it is
// deprecated, an error and hidden, "" if never.
type KotlinSince struct {
	Version string
	// WasExperimental is set if it has @WasExperimental: an API version
	// before Version takes its markers as opt-in requirements, rather
	// than hiding it.
	WasExperimental        bool
	deprecated             bool // it has @DeprecatedSinceKotlin
	warning, error, hidden string
	// base and hidden are its @Deprecated, or nil, and whether it is
	// hidden, before @DeprecatedSinceKotlin raised them.
	base       *Deprecation
	baseHidden bool
}

// sinceOf returns s, or a new KotlinSince if s is nil.
func sinceOf(s *KotlinSince) *KotlinSince {
	if s == nil {
		return &KotlinSince{}
	}
	return s
}

// level returns the level the versions give at API version api: HIDDEN
// with hiddenSince, ERROR with errorSince, or "", of those that the API
// version reaches; NONE if it doesn't reach warningSince, before which
// the declaration isn't deprecated. kc takes the API version as kotlinc
// does, but no newer than the class path, as the standard library's,
// the only one that declares @DeprecatedSinceKotlin, which is its
// classes' metadata version mv.
func (s *KotlinSince) level(api string, mv []int) string {
	if len(mv) >= 2 {
		if v := strconv.Itoa(mv[0]) + "." + strconv.Itoa(mv[1]); !laterThan(v, api) {
			api = v
		}
	}
	reached := func(v string) bool { return v != "" && !laterThan(v, api) }
	switch {
	case s.warning != "" && !reached(s.warning):
		return "NONE"
	case reached(s.hidden):
		return "HIDDEN"
	case reached(s.error):
		return "ERROR"
	}
	return ""
}

// apply sets d and hidden, a declaration's @Deprecated and whether it is
// hidden as it says, to what s makes them at API version api, for
// classes of metadata version mv, keeping what they were.
func (s *KotlinSince) apply(d **Deprecation, hidden *bool, api string, mv []int) {
	if *d != nil {
		base := **d
		s.base = &base
	}
	s.baseHidden = *hidden
	*d, *hidden = s.at(api, mv)
}

// at returns the deprecation of a declaration at API version api, for
// classes of metadata version mv, and whether it is hidden. One whose
// @SinceKotlin version api doesn't reach is hidden, as kotlinc's
// FutureApiDeprecationInfo has it, unless it was experimental.
func (s *KotlinSince) at(api string, mv []int) (*Deprecation, bool) {
	if s.Version != "" && !s.WasExperimental && laterThan(s.Version, api) {
		return &Deprecation{Level: "HIDDEN", Since: s.Version}, true
	}
	d := s.base
	if d != nil {
		c := *d
		d = &c
	}
	if s.deprecated {
		d = sinceDeprecation(d, s.level(api, mv))
	}
	return d, s.baseHidden || d != nil && d.Level == "HIDDEN"
}

// NotYet reports whether the declaration's @SinceKotlin version is later
// than API version api, which kotlinc's opt-in checks take its
// @WasExperimental markers for.
func (s *KotlinSince) NotYet(api string) bool {
	return s != nil && s.Version != "" && laterThan(s.Version, apiOrDefault(api))
}

// DeprecationAt returns the member's deprecation, and whether it is
// hidden from calls, at API version api, which -api-version gives, or ""
// for DefaultAPIVersion: Deprecated and Hidden, which are those at
// DefaultAPIVersion, but no newer than the class's metadata version, as
// kotlinc takes the API version without -api-version. An API version
// given is taken as it is.
func (m *Member) DeprecationAt(api string) (*Deprecation, bool) {
	if m.Since == nil || api == "" {
		return m.Deprecated, m.Hidden
	}
	return m.Since.at(api, nil)
}

// DeprecationAt returns the class's deprecation at API version api, as
// Member's.
func (info *Info) DeprecationAt(api string) *Deprecation {
	if info.Since == nil || api == "" {
		return info.Deprecated
	}
	d, _ := info.Since.at(api, nil)
	return d
}

// apiOrDefault returns api, or DefaultAPIVersion if it is "".
func apiOrDefault(api string) string {
	if api == "" {
		return DefaultAPIVersion
	}
	return api
}

// deprecationPairs reads the element-value pairs of @kotlin.Deprecated,
// whose message and level it sets in d, or, with d nil, those of
// @DeprecatedSinceKotlin, whose versions it sets in since.
func deprecationPairs(r *reader, p *pool, d *Deprecation, since *KotlinSince) {
	if d == nil {
		since.deprecated = true
	}
	for range r.u2() {
		b, err := p.rawUTF8(r.u2())
		if err != nil {
			skipValue(r)
			continue
		}
		switch tag, name := r.u1(), string(b); {
		case d == nil && tag == 's' && name == "warningSince":
			since.warning, _ = p.utf8(r.u2())
		case d == nil && tag == 's' && name == "hiddenSince":
			since.hidden, _ = p.utf8(r.u2())
		case d == nil && tag == 's' && name == "errorSince":
			since.error, _ = p.utf8(r.u2())
		case d != nil && tag == 's' && name == "message":
			d.Message, _ = p.utf8(r.u2())
		case d != nil && tag == 'e' && name == "level":
			r.skip(2) // the enum's type
			d.Level, _ = p.utf8(r.u2())
		default:
			r.pos--
			skipValue(r)
		}
	}
}

// sinceKotlinPairs reads the element-value pairs of @SinceKotlin, whose
// version it sets in since.
func sinceKotlinPairs(r *reader, p *pool, since *KotlinSince) {
	for range r.u2() {
		name, err := p.utf8(r.u2())
		v, ok := readValue(r, p, 1)
		if str, isStr := v.Const.(string); ok && err == nil && name == "version" && isStr {
			since.Version = str
		}
	}
}

// sinceDeprecation returns deprecation d raised to level since, the level
// of the declaration's @DeprecatedSinceKotlin, if that is higher.
func sinceDeprecation(d *Deprecation, since string) *Deprecation {
	if since == "" || d == nil || d.Java {
		return d
	}
	if since == "NONE" {
		return nil
	}
	if since == "HIDDEN" || d.Level == "WARNING" {
		d.Level = since
	}
	return d
}

var errTruncated = errors.New("truncated class file")

// KotlinVersion is the kotlinc release whose language, checks and class
// files kc follows.
const KotlinVersion = "2.5.0"

// DefaultAPIVersion is the API version kotlinc 2.5 compiles against by
// default (-api-version), against which @SinceKotlin's and
// @DeprecatedSinceKotlin's versions are judged.
const DefaultAPIVersion = "2.5"

// FirstAPIVersion and FirstNonDeprecatedAPIVersion are the oldest API
// versions kotlinc 2.5 supports, and doesn't warn of
// (ApiVersion.FIRST_SUPPORTED and FIRST_NON_DEPRECATED).
const (
	FirstAPIVersion              = "2.2"
	FirstNonDeprecatedAPIVersion = "2.3"
)

// ParseAPIVersion checks v, the value of -api-version, as kotlinc does:
// a major.minor version from FirstAPIVersion to language, the language
// version. It returns a warning for a deprecated version. An API version
// before FirstAPIVersion is only for language versions before it, which
// kotlinc 2.5 doesn't have.
func ParseAPIVersion(v, language string) (warning string, err error) {
	known := false
	if major, minor, ok := strings.Cut(v, "."); ok {
		a, err1 := strconv.Atoi(major)
		b, err2 := strconv.Atoi(minor)
		// kotlinc's LanguageVersion: 1.0 to 1.9, then 2.0 to 2.7.
		known = err1 == nil && err2 == nil && strconv.Itoa(a)+"."+strconv.Itoa(b) == v &&
			(a == 1 && b <= 9 || a == 2 && b <= 7)
	}
	switch {
	case !known:
		var supported []string
		for b := 2; b <= 7; b++ {
			supported = append(supported, "2."+strconv.Itoa(b))
		}
		return "", fmt.Errorf("Unknown API version: %s\nSupported API versions: %s", v, strings.Join(supported, ", "))
	case laterThan(v, language):
		return "", fmt.Errorf("-api-version (%s) cannot be greater than -language-version (%s).", v, language)
	case laterThan(FirstAPIVersion, v) && !laterThan(FirstAPIVersion, language):
		return "", fmt.Errorf("API version %s is no longer supported; use version %s or greater instead.", v, FirstAPIVersion)
	case laterThan(FirstNonDeprecatedAPIVersion, v):
		return fmt.Sprintf("API version %s is deprecated and its support will be removed in a future version of Kotlin. Update the version to %s.", v, FirstNonDeprecatedAPIVersion), nil
	}
	return "", nil
}

// LaterThan reports whether version v, major.minor or
// major.minor.patch, is later than version than, as 2.5.1 is later than
// 2.5: their parts compare as numbers.
func LaterThan(v, than string) bool { return laterThan(v, than) }

// laterThan is LaterThan.
func laterThan(v, than string) bool {
	parts := strings.Split(v, ".")
	api := strings.Split(than, ".")
	for len(api) < len(parts) {
		api = append(api, "0")
	}
	for i, p := range parts {
		p = strings.TrimLeft(p, "0")
		q := strings.TrimLeft(api[i], "0")
		if len(p) != len(q) {
			return len(p) > len(q)
		}
		if p != q {
			return p > q
		}
	}
	return false
}

type reader struct {
	b   []byte
	pos int
	err error
}

func (r *reader) u1() byte {
	if r.pos+1 > len(r.b) {
		r.fail()
		return 0
	}
	v := r.b[r.pos]
	r.pos++
	return v
}

func (r *reader) u2() uint16 {
	if r.pos+2 > len(r.b) {
		r.fail()
		return 0
	}
	v := binary.BigEndian.Uint16(r.b[r.pos:])
	r.pos += 2
	return v
}

func (r *reader) u4() uint32 {
	if r.pos+4 > len(r.b) {
		r.fail()
		return 0
	}
	v := binary.BigEndian.Uint32(r.b[r.pos:])
	r.pos += 4
	return v
}

func (r *reader) skip(n int) {
	if n < 0 || r.pos+n > len(r.b) {
		r.fail()
		return
	}
	r.pos += n
}

func (r *reader) fail() {
	if r.err == nil {
		r.err = errTruncated
	}
	r.pos = len(r.b)
}

// pool records where each constant starts; strings are decoded on demand,
// since most of a large pool is never looked at.
type pool struct {
	b    []byte
	tags []byte
	offs []int // offset of each entry's data, after the tag
	// bootstrap is the class's BootstrapMethods: each a method handle and
	// its static arguments, constants of the pool.
	bootstrap [][]uint16
	// strs memoizes decoded Utf8 entries by index, if not nil: Parse's
	// pool, which lives only while it reads, so that a descriptor or an
	// annotation's type that many members share is decoded once.
	strs []string
}

func (p *pool) utf8(i uint16) (string, error) {
	if p.strs != nil && int(i) < len(p.strs) && p.strs[i] != "" {
		return p.strs[i], nil
	}
	b, err := p.rawUTF8(i)
	if err != nil {
		return "", err
	}
	s := decodeModifiedUTF8(b)
	if p.strs != nil {
		p.strs[i] = s
	}
	return s, nil
}

// rawUTF8 returns the bytes of a Utf8 entry as they are, in modified
// UTF-8, for comparing them with an ASCII name without decoding them.
func (p *pool) rawUTF8(i uint16) ([]byte, error) {
	if int(i) >= len(p.tags) || p.tags[i] != tagUtf8 {
		return nil, fmt.Errorf("constant %d is not a Utf8 entry", i)
	}
	off := p.offs[i]
	n := int(binary.BigEndian.Uint16(p.b[off:]))
	return p.b[off+2 : off+2+n], nil
}

func (p *pool) int(i uint16) (int, error) {
	if int(i) >= len(p.tags) || p.tags[i] != tagInteger {
		return 0, fmt.Errorf("constant %d is not an Integer entry", i)
	}
	return int(int32(binary.BigEndian.Uint32(p.b[p.offs[i]:]))), nil
}

// constantValue returns a ConstantValue's Integer, Long, Float, Double or
// String entry, or nil.
func (p *pool) constantValue(i uint16) any {
	kind, n, f, s, err := p.constant(i)
	if err != nil {
		return nil
	}
	switch kind {
	case ConstInt:
		return int32(n)
	case ConstLong:
		return n
	case ConstFloat:
		return float32(f)
	case ConstDouble:
		return f
	case ConstString:
		return s
	}
	return nil
}

func (p *pool) class(i uint16) (string, error) {
	if int(i) >= len(p.tags) || p.tags[i] != tagClass {
		return "", fmt.Errorf("constant %d is not a Class entry", i)
	}
	return p.utf8(binary.BigEndian.Uint16(p.b[p.offs[i]:]))
}

// readPool reads the header of a class file and indexes its constant pool.
func readPool(r *reader) (*pool, error) {
	if r.u4() != 0xCAFEBABE {
		return nil, errors.New("not a class file")
	}
	r.skip(4) // minor and major version
	n := int(r.u2())
	p := &pool{b: r.b, tags: make([]byte, n), offs: make([]int, n)}
	for i := 1; i < n && r.err == nil; i++ {
		tag := r.u1()
		p.tags[i], p.offs[i] = tag, r.pos
		switch tag {
		case tagUtf8:
			r.skip(int(r.u2()))
		case tagClass, tagString, tagMethodType, 19 /* Module */, 20 /* Package */ :
			r.skip(2)
		case tagMethodHandle:
			r.skip(3)
		case tagInteger, tagFloat, tagFieldref, tagMethodref, tagInterfaceMethodref, tagNameAndType,
			tagDynamic, tagInvokeDynamic:
			r.skip(4)
		case tagLong, tagDouble:
			r.skip(8)
			i++ // takes two entries
		default:
			return nil, fmt.Errorf("unknown constant pool tag %d", tag)
		}
	}
	if r.err != nil {
		return nil, r.err
	}
	return p, nil
}

// memos are the pools' memos of Parse, for reuse.
var memos sync.Pool

// Parse reads the declarations of a class file.
func Parse(data []byte) (*Info, error) {
	r := &reader{b: data}
	p, err := readPool(r)
	if err != nil {
		return nil, err
	}

	sp, _ := memos.Get().(*[]string)
	if sp == nil {
		sp = new([]string)
	}
	if cap(*sp) < len(p.tags) {
		*sp = make([]string, len(p.tags))
	}
	p.strs = (*sp)[:len(p.tags)]
	defer func() {
		clear(p.strs)
		memos.Put(sp)
	}()
	must := func(s string, e error) string {
		if e != nil && err == nil {
			err = e
		}
		return s
	}
	// attr reads an attribute's name, as its bytes: only compared with
	// the names this reads.
	attr := func() []byte {
		b, e := p.rawUTF8(r.u2())
		if e != nil && err == nil {
			err = e
		}
		return b
	}
	info := &Info{Access: r.u2(), StabilityInferred: -1}
	info.Name = must(p.class(r.u2()))
	if super := r.u2(); super != 0 {
		info.Super = must(p.class(super))
	}
	info.Interfaces = make([]string, r.u2())
	for i := range info.Interfaces {
		info.Interfaces[i] = must(p.class(r.u2()))
	}
	members := func() []Member {
		ms := make([]Member, r.u2())
		for i := range ms {
			m := &ms[i]
			m.Access = r.u2()
			m.Name = must(p.utf8(r.u2()))
			m.Desc = must(p.utf8(r.u2()))
			for range r.u2() {
				name := attr()
				size := int(r.u4())
				switch {
				case string(name) == "Signature" && size == 2:
					m.Sig = must(p.utf8(r.u2()))
					size = 0
				case string(name) == "ConstantValue" && size == 2:
					m.Constant = p.constantValue(r.u2())
					size = 0
				case string(name) == "AnnotationDefault" && info.Access&AccAnnotation != 0:
					end := r.pos + size
					if v, ok := readValue(r, p, 0); ok {
						m.Default = &v
					}
					r.pos = min(end, len(r.b))
					size = 0
				case string(name) == "Exceptions" && size >= 2:
					end := r.pos + size
					for range r.u2() {
						m.Throws = append(m.Throws, must(p.class(r.u2())))
					}
					r.pos, size = min(end, len(r.b)), 0
				case string(name) == "Deprecated":
					m.Deprecated = javaDeprecation(m.Deprecated)
				case string(name) == "RuntimeVisibleTypeAnnotations", string(name) == "RuntimeInvisibleTypeAnnotations":
					end := min(r.pos+size, len(r.b))
					as := readTypeAnnotations(r, p)
					m.BoundAnnotations = boundAnnotations(m.BoundAnnotations, as, TargetTypeParamBound, TargetTypeParam)
					m.TypeNulls = typeNulls(m.TypeNulls, as)
					r.pos, size = end, 0
				case string(name) == "RuntimeInvisibleParameterAnnotations", string(name) == "RuntimeVisibleParameterAnnotations":
					end := r.pos + size
					n := int(r.u1())
					if len(m.ParamAnnotations) < n {
						m.ParamAnnotations = append(m.ParamAnnotations, make([][]string, n-len(m.ParamAnnotations))...)
					}
					for j := range n {
						for range r.u2() {
							typ, e := p.utf8(r.u2())
							if e != nil {
								break
							}
							m.ParamAnnotations[j] = append(m.ParamAnnotations[j], typ)
							if when := memberAnnotation(r, p, typ); when != "" {
								if len(m.ParamWhen) < n {
									m.ParamWhen = append(m.ParamWhen, make([]string, n-len(m.ParamWhen))...)
								}
								m.ParamWhen[j] = when
							}
						}
					}
					size = end - r.pos
				case string(name) == "RuntimeInvisibleAnnotations":
					end := r.pos + size
					for range r.u2() {
						typ, e := p.utf8(r.u2())
						if e != nil {
							break
						}
						m.Annotations = append(m.Annotations, typ)
						m.LowPriority = m.LowPriority || typ == "Lkotlin/internal/LowPriorityInOverloadResolution;"
						switch typ {
						case "Lkotlin/SinceKotlin;":
							m.Since = sinceOf(m.Since)
							sinceKotlinPairs(r, p, m.Since)
							continue
						case "Lkotlin/WasExperimental;":
							m.Since = sinceOf(m.Since)
							m.Since.WasExperimental = true
						}
						if when := memberAnnotation(r, p, typ); when != "" {
							m.When = when
						}
					}
					size = end - r.pos
				case string(name) == "RuntimeVisibleAnnotations":
					end := r.pos + size
					for range r.u2() {
						typ, e := p.utf8(r.u2())
						if e != nil {
							break
						}
						m.Annotations = append(m.Annotations, typ)
						if typ == JSR305Nonnull {
							m.When = memberAnnotation(r, p, typ)
							continue
						}
						if typ == "Ljava/lang/Deprecated;" {
							m.Deprecated = javaDeprecation(m.Deprecated)
						}
						switch typ {
						case "Lkotlin/Deprecated;":
							d := &Deprecation{Level: "WARNING"}
							deprecationPairs(r, p, d, nil)
							m.Deprecated = d
						case "Lkotlin/DeprecatedSinceKotlin;":
							m.Since = sinceOf(m.Since)
							deprecationPairs(r, p, nil, m.Since)
						default:
							skipPairs(r)
						}
					}
					m.Hidden = m.Hidden || m.Deprecated != nil && m.Deprecated.Level == "HIDDEN"
					size = end - r.pos
				}
				r.skip(size)
			}
		}
		return ms
	}
	info.Fields = members()
	info.Methods = members()
	for range r.u2() {
		name := attr()
		size := int(r.u4())
		switch {
		case string(name) == "Signature" && size == 2:
			info.Sig = must(p.utf8(r.u2()))
			size = 0
		case string(name) == "RuntimeVisibleTypeAnnotations", string(name) == "RuntimeInvisibleTypeAnnotations":
			end := min(r.pos+size, len(r.b))
			as := readTypeAnnotations(r, p)
			info.BoundAnnotations = boundAnnotations(info.BoundAnnotations, as, TargetClassTypeParamBound, TargetClassTypeParam)
			info.TypeNulls = typeNulls(info.TypeNulls, as)
			r.pos, size = end, 0
		case string(name) == "InnerClasses":
			for range r.u2() {
				inner, outer := r.u2(), r.u2()
				r.u2() // the simple name
				access := r.u2()
				if inner == 0 || must(p.class(inner)) != info.Name {
					continue
				}
				ic := &InnerClass{Access: access}
				if outer != 0 {
					ic.Outer = must(p.class(outer))
				}
				info.Inner = ic
			}
			size = 0
		case string(name) == "Deprecated":
			info.Deprecated = javaDeprecation(info.Deprecated)
		case string(name) == "PermittedSubclasses":
			info.Sealed = true
			for range r.u2() {
				info.Permitted = append(info.Permitted, must(p.class(r.u2())))
			}
			size = 0
		case string(name) == "Record":
			end := r.pos + size
			for range r.u2() {
				info.RecordComponents = append(info.RecordComponents, must(p.utf8(r.u2())))
				r.u2() // the descriptor
				for range r.u2() {
					r.u2()
					r.skip(int(r.u4()))
				}
			}
			size = end - r.pos
		case string(name) == "RuntimeVisibleAnnotations":
			end := r.pos + size
			k, e := kotlinMeta(r, p, info)
			if e != nil && err == nil {
				err = e
			}
			info.Kotlin = k
			size = end - r.pos
		case string(name) == "RuntimeInvisibleAnnotations":
			end := r.pos + size
			for range r.u2() {
				typ, e := p.utf8(r.u2())
				if e != nil {
					break
				}
				info.Invisible = append(info.Invisible, typ)
				switch typ {
				case "Lkotlin/SinceKotlin;":
					info.Since = sinceOf(info.Since)
					sinceKotlinPairs(r, p, info.Since)
					continue
				case "Lkotlin/WasExperimental;":
					info.Since = sinceOf(info.Since)
					info.Since.WasExperimental = true
				case jsr305Default:
					// As JSR-305's own stubs may be, kept in the class
					// file only.
					qualifierDefault(r, p, info)
					continue
				case underMigration:
					migrationStatus(r, p, info)
					continue
				case "Landroidx/compose/runtime/internal/StabilityInferred;":
					info.StabilityInferred = intArg(r, p, "parameters")
					continue
				case "Lkotlin/RequiresOptIn;":
					info.OptInLevel = "ERROR"
					for range r.u2() {
						name, _ := p.utf8(r.u2())
						if name != "level" {
							skipValue(r)
							continue
						}
						if v, err := enumValue(r, p); err == nil {
							info.OptInLevel = v
						}
					}
					continue
				case "Lkotlin/SubclassOptInRequired;":
					for range r.u2() {
						name, _ := p.utf8(r.u2())
						v, ok := readValue(r, p, 1)
						if !ok || name != "markerClass" {
							continue
						}
						for _, e := range append([]ElementValue{v}, v.Elems...) {
							if e.Tag == 'c' && strings.HasPrefix(e.Class, "L") && strings.HasSuffix(e.Class, ";") {
								info.SubclassOptIn = append(info.SubclassOptIn, e.Class[1:len(e.Class)-1])
							}
						}
					}
					continue
				}
				skipPairs(r)
			}
			size = end - r.pos
		}
		r.skip(size)
	}
	if r.err != nil {
		return nil, r.err
	}
	if err != nil {
		return nil, err
	}
	var mv []int
	if info.Kotlin != nil {
		mv = info.Kotlin.MV
	}
	info.NullMarked = NullMarkedOf(info.Visible, info.Invisible)
	for i := range info.Methods {
		info.Methods[i].NullMarked = NullMarkedOf(info.Methods[i].Annotations)
	}
	for _, ms := range [][]Member{info.Fields, info.Methods} {
		for i := range ms {
			if m := &ms[i]; m.Since != nil {
				m.Since.apply(&m.Deprecated, &m.Hidden, DefaultAPIVersion, mv)
			}
		}
	}
	if info.Since != nil {
		hidden := false
		info.Since.apply(&info.Deprecated, &hidden, DefaultAPIVersion, mv)
	}
	return info, nil
}

// kotlinMeta reads a RuntimeVisibleAnnotations attribute and returns the
// arguments of @kotlin.Metadata, if present. It records an annotation
// class's retention and targets in info, and the others' descriptors.
// With info nil it skips d1 and d2, for a reader that needs only xs.
func kotlinMeta(r *reader, p *pool, info *Info) (*KotlinMeta, error) {
	full := info != nil
	if !full {
		info = &Info{}
	}
	var meta *KotlinMeta
	for range r.u2() {
		typ, err := p.utf8(r.u2())
		if err != nil {
			return nil, err
		}
		switch typ {
		case "Ljava/lang/annotation/Retention;":
			for range r.u2() {
				r.skip(2) // value
				if v, err := enumValue(r, p); err == nil {
					info.Retention = v
				}
			}
			continue
		case "Ljava/lang/annotation/Repeatable;":
			for range r.u2() {
				r.skip(2) // value
				if r.u1() != 'c' {
					r.pos--
					skipValue(r)
					continue
				}
				if d, err := p.utf8(r.u2()); err == nil && strings.HasPrefix(d, "L") && strings.HasSuffix(d, ";") {
					info.Repeatable = d[1 : len(d)-1]
				}
			}
			continue
		case "Lkotlinx/serialization/Serializable;":
			info.Visible = append(info.Visible, typ)
			for range r.u2() {
				name, err := p.utf8(r.u2())
				if err != nil {
					return nil, err
				}
				if r.u1() != 'c' || name != "with" {
					r.pos--
					skipValue(r)
					continue
				}
				if d, err := p.utf8(r.u2()); err == nil && strings.HasPrefix(d, "L") && strings.HasSuffix(d, ";") {
					info.SerialWith = d[1 : len(d)-1]
				}
			}
			continue
		case JSR305Nonnull:
			info.Visible = append(info.Visible, typ)
			info.NonnullWhen = memberAnnotation(r, p, typ)
			continue
		case jsr305Default:
			info.Visible = append(info.Visible, typ)
			qualifierDefault(r, p, info)
			continue
		case underMigration:
			info.Visible = append(info.Visible, typ)
			migrationStatus(r, p, info)
			continue
		case "Lkotlin/annotation/Target;", "Ljava/lang/annotation/Target;":
			var vs []string
			for range r.u2() {
				r.skip(2) // allowedTargets or value
				arrayValue(r, func() error {
					v, err := enumValue(r, p)
					vs = append(vs, v)
					return err
				})
			}
			if typ == "Lkotlin/annotation/Target;" {
				info.KotlinTargets = vs
			} else {
				info.JavaTargets = vs
			}
			continue
		}
		if typ == "Lkotlin/coroutines/jvm/internal/DebugMetadata;" {
			info.DebugMetadata = map[string][]string{}
			for range r.u2() {
				name, err := p.utf8(r.u2())
				if err != nil {
					return nil, err
				}
				if info.DebugMetadata[name], err = constValues(r, p); err != nil {
					return nil, fmt.Errorf("@DebugMetadata %s: %w", name, err)
				}
			}
			continue
		}
		if typ == "Lkotlin/jvm/PurelyImplements;" {
			info.Visible = append(info.Visible, typ)
			for range r.u2() {
				name, err := p.utf8(r.u2())
				if err != nil {
					return nil, err
				}
				if r.u1() != 's' || name != "value" {
					r.pos--
					skipValue(r)
					continue
				}
				if v, err := p.utf8(r.u2()); err == nil {
					info.PurelyImplements = v
				}
			}
			continue
		}
		if typ == "Lkotlin/Deprecated;" {
			info.Visible = append(info.Visible, typ)
			d := &Deprecation{Level: "WARNING"}
			deprecationPairs(r, p, d, nil)
			info.Deprecated = d
			continue
		}
		if typ == "Lkotlin/DeprecatedSinceKotlin;" {
			info.Visible = append(info.Visible, typ)
			info.Since = sinceOf(info.Since)
			deprecationPairs(r, p, nil, info.Since)
			continue
		}
		if typ != "Lkotlin/Metadata;" {
			if typ == "Ljava/lang/Deprecated;" {
				info.Deprecated = javaDeprecation(info.Deprecated)
			}
			info.Visible = append(info.Visible, typ)
			skipPairs(r)
			continue
		}
		meta = &KotlinMeta{K: 1}
		for range r.u2() {
			name, err := p.rawUTF8(r.u2())
			if err != nil {
				return nil, err
			}
			switch string(name) {
			case "k":
				meta.K, err = intValue(r, p)
				meta.KWritten = true
			case "xi":
				meta.XI, err = intValue(r, p)
			case "xs":
				meta.XS, err = stringValue(r, p)
			case "pn":
				meta.PN, err = stringValue(r, p)
			case "mv":
				err = arrayValue(r, func() error {
					v, err := intValue(r, p)
					meta.MV = append(meta.MV, v)
					return err
				})
			case "d1":
				if !full {
					skipValue(r)
					break
				}
				err = arrayValue(r, func() error {
					if tag := r.u1(); tag != 's' {
						return fmt.Errorf("element value %q, want s", tag)
					}
					v, err := p.rawUTF8(r.u2())
					meta.D1 = append(meta.D1, v)
					return err
				})
			case "d2":
				if !full {
					skipValue(r)
					break
				}
				err = arrayValue(r, func() error {
					v, err := stringValue(r, p)
					meta.D2 = append(meta.D2, v)
					return err
				})
			default:
				skipValue(r)
			}
			if err != nil {
				return nil, fmt.Errorf("@kotlin.Metadata %s: %w", name, err)
			}
		}
	}
	return meta, r.err
}

func intValue(r *reader, p *pool) (int, error) {
	if tag := r.u1(); tag != 'I' {
		return 0, fmt.Errorf("element value %q, want I", tag)
	}
	return p.int(r.u2())
}

// enumValue reads an enum constant's element value and returns the
// constant's name.
func enumValue(r *reader, p *pool) (string, error) {
	if tag := r.u1(); tag != 'e' {
		r.pos-- // let the caller's skipping see the tag
		skipValue(r)
		return "", fmt.Errorf("element value %q, want e", tag)
	}
	r.skip(2) // the enum's type
	return p.utf8(r.u2())
}

func stringValue(r *reader, p *pool) (string, error) {
	if tag := r.u1(); tag != 's' {
		return "", fmt.Errorf("element value %q, want s", tag)
	}
	return p.utf8(r.u2())
}

func arrayValue(r *reader, elem func() error) error {
	if tag := r.u1(); tag != '[' {
		return fmt.Errorf("element value %q, want [", tag)
	}
	for range r.u2() {
		if err := elem(); err != nil {
			return err
		}
	}
	return nil
}

// constValues reads an element value that is a string or int constant,
// or an array of them, as strings.
func constValues(r *reader, p *pool) ([]string, error) {
	switch tag := r.u1(); tag {
	case 's':
		s, err := p.utf8(r.u2())
		return []string{s}, err
	case 'I':
		v, err := p.int(r.u2())
		return []string{strconv.Itoa(v)}, err
	case '[':
		out := []string{}
		for range r.u2() {
			vs, err := constValues(r, p)
			if err != nil {
				return nil, err
			}
			out = append(out, vs...)
		}
		return out, nil
	default:
		return nil, fmt.Errorf("element value %q, want a string or an int", tag)
	}
}

// intArg reads an annotation's element-value pairs and returns its Int
// argument name, or -1.
func intArg(r *reader, p *pool, name string) int {
	v := -1
	for range r.u2() {
		n, _ := p.utf8(r.u2())
		if r.u1() != 'I' || n != name {
			r.pos--
			skipValue(r)
			continue
		}
		if i, err := p.int(r.u2()); err == nil {
			v = i
		}
	}
	return v
}

// readValue reads an element value, or reports false if it can't. Depth
// bounds the nesting of a malformed class file.
func readValue(r *reader, p *pool, depth int) (ElementValue, bool) {
	if depth > 32 {
		return ElementValue{}, false
	}
	v := ElementValue{Tag: r.u1()}
	switch v.Tag {
	case 'B', 'C', 'I', 'S', 'Z':
		n, err := p.int(r.u2())
		v.Const = int64(n)
		return v, err == nil
	case 'J', 'F', 'D':
		c := p.constantValue(r.u2())
		switch c := c.(type) {
		case int64:
			v.Const = c
			return v, v.Tag == 'J'
		case float32:
			v.Const = c
			return v, v.Tag == 'F'
		case float64:
			v.Const = c
			return v, v.Tag == 'D'
		}
		return v, false
	case 's':
		s, err := p.utf8(r.u2())
		v.Const = s
		return v, err == nil
	case 'e':
		t, err1 := p.utf8(r.u2())
		n, err2 := p.utf8(r.u2())
		v.Enum = [2]string{t, n}
		return v, err1 == nil && err2 == nil
	case 'c':
		s, err := p.utf8(r.u2())
		v.Class = s
		return v, err == nil
	case '@':
		t, err := p.utf8(r.u2())
		if err != nil {
			return v, false
		}
		v.Ann = &Annotation{Type: t}
		for range r.u2() {
			name, err := p.utf8(r.u2())
			e, ok := readValue(r, p, depth+1)
			if err != nil || !ok {
				return v, false
			}
			v.Ann.Values = append(v.Ann.Values, ElementPair{Name: name, Value: e})
		}
		return v, r.err == nil
	case '[':
		for range r.u2() {
			e, ok := readValue(r, p, depth+1)
			if !ok {
				return v, false
			}
			v.Elems = append(v.Elems, e)
		}
		return v, r.err == nil
	}
	return v, false
}

// JSR305Nonnull is the descriptor of JSR-305's @javax.annotation.Nonnull.
const JSR305Nonnull = "Ljavax/annotation/Nonnull;"

// Nullability returns the nullability annotations that annotations as,
// a member's or a parameter's, are to kotlinc, given when, the when
// element of JSR-305's @Nonnull among them (Member.When): as, but with
// @Nonnull as @CheckForNull, which JSR-305 declares as
// @Nonnull(when = When.MAYBE), for MAYBE and NEVER, and left out, which
// leaves a platform type, for UNKNOWN or another value.
func Nullability(as []string, when string) []string {
	if when == "" {
		return as
	}
	out := make([]string, 0, len(as))
	for _, a := range as {
		switch {
		case a != JSR305Nonnull:
			out = append(out, a)
		case when == "MAYBE" || when == "NEVER":
			out = append(out, "Ljavax/annotation/CheckForNull;")
		}
	}
	return out
}

// underMigration is the descriptor of kotlin-annotations-jvm's
// @UnderMigration.
const underMigration = "Lkotlin/annotations/jvm/UnderMigration;"

// migrationStatus reads the elements of an @UnderMigration into
// info.MigrationStatus.
func migrationStatus(r *reader, p *pool, info *Info) {
	for range r.u2() {
		name, err := p.utf8(r.u2())
		v, ok := readValue(r, p, 1)
		if ok && err == nil && name == "status" && v.Tag == 'e' && v.Enum[0] == "Lkotlin/annotations/jvm/MigrationStatus;" {
			info.MigrationStatus = v.Enum[1]
		}
	}
}

// jsr305Default is the descriptor of JSR-305's @TypeQualifierDefault.
const jsr305Default = "Ljavax/annotation/meta/TypeQualifierDefault;"

// qualifierDefault reads the element-value pairs of a class's
// @TypeQualifierDefault into info.QualifierDefault.
func qualifierDefault(r *reader, p *pool, info *Info) {
	info.QualifierDefault = []string{}
	for range r.u2() {
		r.skip(2) // value
		arrayValue(r, func() error {
			v, err := enumValue(r, p)
			info.QualifierDefault = append(info.QualifierDefault, v)
			return err
		})
	}
}

// memberAnnotation reads the element-value pairs of a field's, method's
// or parameter's annotation of type typ, and returns, if it is JSR-305's
// @Nonnull, its when element as Member.When has it; "" otherwise.
func memberAnnotation(r *reader, p *pool, typ string) string {
	if typ != JSR305Nonnull {
		skipPairs(r)
		return ""
	}
	when := ""
	for range r.u2() {
		name, err := p.utf8(r.u2())
		v, ok := readValue(r, p, 1)
		switch {
		case !ok:
			return ""
		case err != nil || name != "when":
		case v.Tag == 'e' && v.Enum[0] == "Ljavax/annotation/meta/When;":
			when = v.Enum[1]
		default:
			when = "?"
		}
	}
	if when == "ALWAYS" {
		return ""
	}
	return when
}

func skipPairs(r *reader) {
	for range r.u2() {
		r.skip(2) // name
		skipValue(r)
	}
}

func skipValue(r *reader) {
	switch r.u1() {
	case 'e':
		r.skip(4)
	case '@':
		r.skip(2)
		skipPairs(r)
	case '[':
		for range r.u2() {
			skipValue(r)
		}
	default: // a constant or a class
		r.skip(2)
	}
}

// decodeModifiedUTF8 decodes the string encoding used in class files.
func decodeModifiedUTF8(b []byte) string {
	ascii := true
	for _, c := range b {
		if c == 0 || c >= 0x80 {
			ascii = false
			break
		}
	}
	if ascii {
		return string(b)
	}
	// Straight to UTF-8, without the UTF-16 units in between: Kotlin
	// metadata is mostly such strings, and the copies were a tenth of
	// reading it. Lone surrogates become U+FFFD, as utf16.Decode makes them.
	out := make([]byte, 0, len(b)+len(b)/2)
	for i := 0; i < len(b); {
		u, n := modifiedUnit(b, i)
		if n == 0 {
			break
		}
		i += n
		r := rune(u)
		if utf16.IsSurrogate(r) {
			r = utf8.RuneError
			if u < 0xDC00 { // a high surrogate: is a low one next?
				if u2, n2 := modifiedUnit(b, i); n2 > 0 && u2 >= 0xDC00 && u2 < 0xE000 {
					r = utf16.DecodeRune(rune(u), rune(u2))
					i += n2
				}
			}
		}
		out = utf8.AppendRune(out, r)
	}
	return string(out)
}

// modifiedUnit decodes the UTF-16 unit of modified UTF-8 at b[i:], and
// returns it and its length in bytes, or 0 at a truncated end.
func modifiedUnit(b []byte, i int) (uint16, int) {
	if i >= len(b) {
		return 0, 0
	}
	c := b[i]
	switch {
	case c < 0x80:
		return uint16(c), 1
	case c&0xE0 == 0xC0 && i+1 < len(b):
		return uint16(c&0x1F)<<6 | uint16(b[i+1]&0x3F), 2
	case i+2 < len(b):
		return uint16(c&0x0F)<<12 | uint16(b[i+1]&0x3F)<<6 | uint16(b[i+2]&0x3F), 3
	}
	return 0, 0
}
