package kmeta

import (
	"encoding/binary"
	"math"
	"strings"

	"github.com/barteo/kotlin-compiler-go/internal/langfeat"
)

// Encoding @kotlin.Metadata: the inverse of the decoders, writing the
// messages of metadata.proto and jvm_metadata.proto as kotlinc does,
// fields in their numbers' order and default values left out.

// Header is the arguments of a @kotlin.Metadata annotation.
type Header struct {
	K  int
	MV []int
	XI int
	D1 []string
	D2 []string
	XS string // a multi-file part's facade
}

// Version is the metadata version kc writes by default, kotlinc 2.5's,
// which kotlinc 2.4 and later read (kotlinc reads one version ahead of its
// own). With a -language-version it is that version's.
var Version = langfeat.Latest.Metadata()

// XI is the extra flags kotlinc 2.x writes: 16 for code compiled by the
// JVM IR backend, 32 for its stable ABI.
const XI = 48

// XIPublicABI marks a class of the body of an inline function that other
// modules copy, one that isn't private: kotlinc's inliner, run with
// assertions, refuses to copy an anonymous class without it.
const XIPublicABI = 128

// XIPreRelease marks a class file of a compilation with a pre-release
// language feature, which kotlinc's stable releases refuse to read.
const XIPreRelease = 2

// XINoReflect is the flag kotlinc writes on synthetic classes that
// kotlin-reflect doesn't see: lambdas' and companion blocks' holders.
const XINoReflect = 256

// XIPublicSynthetic is the visibility, public, that kotlinc writes in xi's
// bits 8 and up for a public synthetic class: a DefaultImpls class.
const XIPublicSynthetic = 3 << 8

// enc appends protobuf fields to b.
type enc struct{ b []byte }

func (e *enc) key(field, wire int) { e.b = binary.AppendUvarint(e.b, uint64(field)<<3|uint64(wire)) }

// int writes an int32 field: a negative value takes ten bytes, as
// protobuf sign-extends it.
func (e *enc) int(field, v int) {
	e.key(field, wireVarint)
	e.b = binary.AppendUvarint(e.b, uint64(int64(int32(v))))
}

func (e *enc) bool(field int, v bool) {
	if v {
		e.int(field, 1)
	}
}

func (e *enc) msg(field int, b []byte) {
	e.key(field, wireBytes)
	e.b = binary.AppendUvarint(e.b, uint64(len(b)))
	e.b = append(e.b, b...)
}

func (e *enc) packed(field int, vs []int) {
	if len(vs) == 0 {
		return
	}
	var p []byte
	for _, v := range vs {
		p = binary.AppendUvarint(p, uint64(int64(int32(v))))
	}
	e.msg(field, p)
}

// stringTable builds the strings a message refers to: the d2 strings and
// the records of a StringTableTypes message (JvmStringTable).
type stringTable struct {
	strs    []string // d2
	records []strRecord
	index   map[strKey]int
	local   []int // the indices of local class names
	// qualified makes class ids indices into qnames, a QualifiedNameTable,
	// as .kotlin_module and .kotlin_builtins files have them, not JVM
	// descriptors in the string table.
	qualified bool
	qnames    []qname
	qindex    map[[2]int]int // by parent and short name
}

type strKey struct {
	s     string
	class bool
}

type strRecord struct {
	predefined int // -1 if none
	op         int
}

func newStringTable() *stringTable { return &stringTable{index: map[strKey]int{}} }

// str returns the index of a string.
func (t *stringTable) str(s string) int {
	k := strKey{s, false}
	if i, ok := t.index[k]; ok {
		return i
	}
	i := len(t.strs)
	t.strs = append(t.strs, s)
	t.records = append(t.records, strRecord{predefined: -1})
	t.index[k] = i
	return i
}

// class returns the index of a class id, kotlin/collections/Map.Entry: a
// predefined one, or its descriptor with DESC_TO_CLASS_ID, as kotlinc
// writes it.
func (t *stringTable) class(id string) int {
	if t.qualified {
		return t.qualifiedName(id)
	}
	k := strKey{id, true}
	if i, ok := t.index[k]; ok {
		return i
	}
	r := strRecord{predefined: -1}
	s := ""
	for j, p := range predefined {
		if p == id {
			r.predefined = j
		}
	}
	switch {
	case r.predefined >= 0:
	case strings.Contains(id, "$"):
		// A local or anonymous class, whose name keeps its '$'s: a plain
		// string, listed as a local name.
		s = id
		t.local = append(t.local, len(t.strs))
	default:
		r.op = opDescToClassID
		s = "L" + strings.ReplaceAll(id, ".", "$") + ";"
	}
	i := len(t.strs)
	t.strs = append(t.strs, s)
	t.records = append(t.records, r)
	t.index[k] = i
	return i
}

// qualifiedName returns the index in the qualified name table of class id
// kotlin/collections/Map.Entry: of its last class, whose parents are its
// outer classes and then its packages.
func (t *stringTable) qualifiedName(id string) int {
	pkg, cls := "", id
	if i := strings.LastIndexByte(id, '/'); i >= 0 {
		pkg, cls = id[:i], id[i+1:]
	}
	parent := -1
	add := func(short string, kind int) {
		k := [2]int{parent, t.str(short)}
		i, ok := t.qindex[k]
		if !ok {
			i = len(t.qnames)
			t.qnames = append(t.qnames, qname{parent: parent, short: k[1], kind: kind})
			t.qindex[k] = i
		}
		parent = i
	}
	if pkg != "" {
		for _, p := range strings.Split(pkg, "/") {
			add(p, qnamePackage)
		}
	}
	for _, c := range strings.Split(cls, ".") {
		add(c, qnameClass)
	}
	return parent
}

// tables encodes the StringTable and QualifiedNameTable messages of a
// qualified table.
func (t *stringTable) tables() (strs, qnames []byte) {
	var s, q enc
	for _, x := range t.strs {
		s.msg(1, []byte(x))
	}
	for _, n := range t.qnames {
		var e enc
		if n.parent != -1 {
			e.int(1, n.parent)
		}
		e.int(2, n.short)
		if n.kind != qnamePackage {
			e.int(3, n.kind)
		}
		q.msg(1, e.b)
	}
	return s.b, q.b
}

// types encodes the StringTableTypes message: records, with runs of equal
// ones in one record with a range.
func (t *stringTable) types() []byte {
	var e enc
	for i := 0; i < len(t.records); {
		r := t.records[i]
		n := 1
		for i+n < len(t.records) && t.records[i+n] == r {
			n++
		}
		var re enc
		if n > 1 {
			re.int(1, n)
		}
		if r.predefined >= 0 {
			re.int(2, r.predefined)
		}
		if r.op != opNone {
			re.int(3, r.op)
		}
		e.msg(1, re.b)
		i += n
	}
	e.packed(5, t.local)
	return e.b
}

// encodeD1 encodes bytes as the d1 strings, in BitEncoding's UTF-8 mode:
// a leading U+0000, then one char per byte, split so that each string's
// modified UTF-8 takes at most 65535 bytes, as a class file's Utf8
// constants must.
func encodeD1(b []byte) []string {
	var out []string
	var cur []rune
	size := 0
	flush := func() {
		out = append(out, string(cur))
		cur, size = nil, 0
	}
	add := func(r rune) {
		n := 1
		if r == 0 || r >= 0x80 {
			n = 2
		}
		if size+n > 65535 {
			flush()
		}
		cur = append(cur, r)
		size += n
	}
	add(0)
	for _, c := range b {
		add(rune(c))
	}
	flush()
	return out
}

// writer encodes messages, with the string table their indices refer to.
type writer struct {
	st *stringTable
	// lang is the language version the metadata is written at.
	lang langfeat.Version
	// reqs are the encoded VersionRequirements of the class's or
	// package's VersionRequirementTable, which its declarations' version
	// requirements index, and reqIDs their indices.
	reqs   [][]byte
	reqIDs map[string]int
}

// requirements writes the version requirements rs of a declaration as
// field 31, indices into the table.
func (w *writer) requirements(e *enc, rs []VersionRequirement) {
	for _, r := range rs {
		var x enc
		if r.Major < 8 && r.Minor < 16 && r.Patch < 128 {
			x.int(1, r.Major|r.Minor<<3|r.Patch<<7)
		} else {
			x.int(2, r.Major|r.Minor<<8|r.Patch<<16)
		}
		if r.Level != RequireError {
			x.int(3, int(r.Level))
		}
		if r.ErrorCode != 0 {
			x.int(4, r.ErrorCode)
		}
		if r.Message != "" {
			x.int(5, w.st.str(r.Message))
		}
		if r.Kind != RequireLanguage {
			x.int(6, int(r.Kind))
		}
		id, ok := w.reqIDs[string(x.b)]
		if !ok {
			if w.reqIDs == nil {
				w.reqIDs = map[string]int{}
			}
			id = len(w.reqs)
			w.reqIDs[string(x.b)] = id
			w.reqs = append(w.reqs, x.b)
		}
		e.int(31, id)
	}
}

// requirementTable writes the table of the version requirements written,
// as field 32, if there are any.
func (w *writer) requirementTable(e *enc) {
	if len(w.reqs) == 0 {
		return
	}
	var t enc
	for _, r := range w.reqs {
		t.msg(1, r)
	}
	e.msg(32, t.b)
}

func (w *writer) header(k int, msg []byte) Header {
	stt := w.st.types()
	b := binary.AppendUvarint(nil, uint64(len(stt)))
	b = append(b, stt...)
	b = append(b, msg...)
	d2 := w.st.strs
	if d2 == nil {
		d2 = []string{}
	}
	return Header{K: k, MV: w.lang.Metadata(), XI: XI, D1: encodeD1(b), D2: d2}
}

// WriteClass encodes a class's metadata (kind 1) at language version lang.
func WriteClass(c *Class, lang langfeat.Version) Header {
	w := &writer{st: newStringTable(), lang: lang}
	return w.header(KindClassFile, w.class(c))
}

// WritePackage encodes a file facade's metadata (kind 2) at language
// version lang.
func WritePackage(p *PackageData, lang langfeat.Version) Header {
	w := &writer{st: newStringTable(), lang: lang}
	var e enc
	for _, f := range p.Funcs {
		e.msg(3, w.function(f))
	}
	for _, pr := range p.Props {
		e.msg(4, w.property(pr))
	}
	for _, a := range p.Aliases {
		e.msg(5, w.typeAlias(a))
	}
	if p.ModuleName != "" {
		e.int(101, w.st.str(p.ModuleName))
	}
	w.requirementTable(&e)
	for _, l := range p.Locals {
		e.msg(102, w.property(l))
	}
	return w.header(KindFileFacade, e.b)
}

// WriteSynthetic returns the metadata of a synthetic class (kind 3),
// which has no messages.
func WriteSynthetic() Header { return Header{K: KindSynthetic, MV: Version, XI: XI} }

// XILocal is the extra flag kotlinc writes on the synthetic classes of
// local code: continuations and lambdas.
const XILocal = 512

// WriteLocalSynthetic returns the metadata of a synthetic class of local
// code, such as a continuation class.
func WriteLocalSynthetic() Header { return Header{K: KindSynthetic, MV: Version, XI: XI | XILocal} }

// XILambda are the extra flags kotlinc writes on a lambda's class.
const XILambda = XI | 256 | 1024

// XIInlineLambda are the extra flags kotlinc writes on the class of a
// lambda, or of a SAM conversion, in the body of an inline function other
// modules copy: those of a lambda, with 512 in place of 1024, and
// XIPublicABI.
const XIInlineLambda = XI | XIPublicABI | 256 | XILocal

// WriteLambda encodes the metadata of a lambda's class (kind 3): its
// function, as kotlinc writes it, named <anonymous>, without a JVM
// signature, at language version lang.
func WriteLambda(f *Function, lang langfeat.Version) Header {
	w := &writer{st: newStringTable(), lang: lang}
	types := make([]*Type, 0, len(f.Params)+1)
	if f.Recv != nil {
		types = append(types, f.Recv)
	}
	for _, p := range f.Params {
		types = append(types, p.Type)
	}
	if f.JVM.Name == "" {
		// None, unless given: a serializable lambda's class has invoke's.
		f.JVM = JVMSig{Name: f.Name, Desc: defaultDesc(types, f.Ret)}
	}
	h := w.header(KindSynthetic, w.function(f))
	h.XI = XILambda
	return h
}

func (w *writer) class(c *Class) []byte {
	var e enc
	if c.Flags != 6 {
		e.int(1, int(c.Flags))
	}
	e.int(3, w.st.class(c.Name))
	if c.Companion != "" {
		e.int(4, w.st.str(c.Companion))
	}
	for _, p := range c.TypeParams {
		e.msg(5, w.typeParam(p))
	}
	for _, t := range c.Supers {
		e.msg(6, w.typ(t))
	}
	if len(c.Nested) > 0 {
		ids := make([]int, len(c.Nested))
		for i, n := range c.Nested {
			ids[i] = w.st.str(n)
		}
		e.packed(7, ids)
	}
	for _, k := range c.Ctors {
		e.msg(8, w.constructor(k))
	}
	for _, f := range c.Funcs {
		e.msg(9, w.function(f))
	}
	for _, p := range c.Props {
		e.msg(10, w.property(p))
	}
	for _, a := range c.Aliases {
		e.msg(11, w.typeAlias(a))
	}
	for i, n := range c.EnumEntries {
		var ee enc
		ee.int(1, w.st.str(n))
		if i < len(c.EntryAnnotations) {
			w.annotations(&ee, 2, c.EntryAnnotations[i])
		}
		e.msg(13, ee.b)
	}
	if len(c.SealedSubclasses) > 0 {
		ids := make([]int, len(c.SealedSubclasses))
		for i, n := range c.SealedSubclasses {
			ids[i] = w.st.class(n)
		}
		e.packed(16, ids)
	}
	if c.UnderlyingProp != "" {
		e.int(17, w.st.str(c.UnderlyingProp))
	}
	if c.Underlying != nil {
		e.msg(18, w.typ(c.Underlying))
	}
	w.annotations(&e, 25, c.Annotations)
	w.requirements(&e, c.Requirements)
	w.requirementTable(&e)
	for _, pd := range c.PluginData {
		var x enc
		x.int(1, w.st.str(pd.Plugin))
		x.msg(2, pd.Data)
		e.msg(33, x.b)
	}
	if c.ModuleName != "" {
		e.int(101, w.st.str(c.ModuleName))
	}
	for _, l := range c.Locals {
		e.msg(102, w.property(l))
	}
	if c.JVMFlags != 0 {
		e.int(104, c.JVMFlags)
	}
	for _, n := range c.SerialProps {
		e.int(18000, w.st.str(n)) // SerializationPluginMetadataExtensions.propertiesNamesInProgramOrder
	}
	return e.b
}

func (w *writer) constructor(k *Constructor) []byte {
	var e enc
	if k.Flags != 6 {
		e.int(1, int(k.Flags))
	}
	for _, p := range k.Params {
		e.msg(2, w.param(p))
	}
	w.annotations(&e, 3, k.Annotations)
	w.requirements(&e, k.Requirements)
	types := make([]*Type, len(k.Params))
	for i, p := range k.Params {
		types[i] = p.Type
	}
	var s enc
	if k.JVM.Name != "<init>" {
		s.int(1, w.st.str(k.JVM.Name))
	}
	if d := defaultDesc(types, &Type{Class: "kotlin/Unit"}); k.JVM.Desc != d || d == "" {
		s.int(2, w.st.str(k.JVM.Desc))
	}
	if s.b != nil {
		e.msg(100, s.b)
	}
	return e.b
}

func (w *writer) function(f *Function) []byte {
	var e enc
	e.int(2, w.st.str(f.Name))
	e.msg(3, w.typ(f.Ret))
	for _, p := range f.TypeParams {
		e.msg(4, w.typeParam(p))
	}
	if f.Recv != nil {
		e.msg(5, w.typ(f.Recv))
	}
	for _, p := range f.Params {
		e.msg(6, w.param(p))
	}
	if f.Flags != 6 {
		e.int(9, int(f.Flags))
	}
	for _, p := range f.ContextParams {
		e.msg(10, w.typ(p.Type))
	}
	for _, a := range f.Annotations {
		var x enc
		x.int(1, w.st.class(a))
		e.msg(12, x.b)
	}
	w.annotations(&e, 12, f.AnnotationArgs)
	for _, p := range f.ContextParams {
		e.msg(13, w.param(p))
	}
	if f.CompanionRecv != nil {
		e.msg(14, w.typ(f.CompanionRecv))
	}
	w.requirements(&e, f.Requirements)
	if c := (Contract{InPlace: f.InPlace, Implies: f.Implies, CondReturns: f.CondReturns, HoldsIn: f.HoldsIn, ResultOf: f.ResultOf, Returned: f.Returned}); !c.empty() {
		e.msg(32, w.contract(&c))
	}
	for _, pd := range f.PluginData {
		var x enc
		x.int(1, w.st.str(pd.Plugin))
		x.msg(2, pd.Data)
		e.msg(33, x.b)
	}
	w.annotations(&e, 34, f.RecvAnnotations)
	types := make([]*Type, 0, len(f.Params)+1)
	if f.Recv != nil {
		types = append(types, f.Recv)
	}
	for _, p := range f.Params {
		types = append(types, p.Type)
	}
	var s enc
	if f.JVM.Name != f.Name {
		s.int(1, w.st.str(f.JVM.Name))
	}
	if d := defaultDesc(types, f.Ret); f.JVM.Desc != d || d == "" || f.CompanionRecv != nil {
		// A companion extension's too, which kotlinc writes.
		s.int(2, w.st.str(f.JVM.Desc))
	}
	if s.b != nil {
		e.msg(100, s.b)
	}
	return e.b
}

func (w *writer) property(p *Property) []byte {
	var e enc
	e.int(2, w.st.str(p.Name))
	e.msg(3, w.typ(p.Type))
	for _, tp := range p.TypeParams {
		e.msg(4, w.typeParam(tp))
	}
	if p.Recv != nil {
		e.msg(5, w.typ(p.Recv))
	}
	if p.SetterParam != nil {
		e.msg(6, w.param(p.SetterParam))
	}
	if p.GetterFlags != p.Flags&0x3f {
		e.int(7, int(p.GetterFlags))
	}
	if p.SetterFlags != p.Flags&0x3f {
		e.int(8, int(p.SetterFlags))
	}
	if p.Flags != 518 {
		e.int(11, int(p.Flags))
	}
	for _, c := range p.ContextParams {
		e.msg(12, w.typ(c.Type))
	}
	for _, c := range p.ContextParams {
		e.msg(17, w.param(c))
	}
	if p.CompanionRecv != nil {
		e.msg(18, w.typ(p.CompanionRecv))
	}
	w.annotations(&e, 14, p.Annotations)
	w.annotations(&e, 15, p.GetterAnnotations)
	w.annotations(&e, 16, p.SetterAnnotations)
	w.requirements(&e, p.Requirements)
	w.annotations(&e, 33, p.RecvAnnotations)
	w.annotations(&e, 34, p.FieldAnnotations)
	w.annotations(&e, 35, p.DelegateAnnotations)
	if c := p.GetterContract; c != nil && !c.empty() {
		e.msg(40, w.contract(c))
	}
	if c := p.SetterContract; c != nil && !c.empty() {
		e.msg(41, w.contract(c))
	}
	var sig enc
	if p.Field != nil {
		var s enc
		if p.Field.Name != p.Name {
			s.int(1, w.st.str(p.Field.Name))
		}
		if d := mapTypeDefault(p.Type); p.Field.Desc != d || d == "" {
			s.int(2, w.st.str(p.Field.Desc))
		}
		sig.msg(1, s.b)
	}
	method := func(field int, m *JVMSig) {
		if m != nil {
			var s enc
			s.int(1, w.st.str(m.Name))
			s.int(2, w.st.str(m.Desc))
			sig.msg(field, s.b)
		}
	}
	method(2, p.Synthetic)
	method(3, p.Getter)
	method(4, p.Setter)
	method(5, p.DelegateMethod)
	if sig.b != nil {
		e.msg(100, sig.b)
	}
	return e.b
}

func (w *writer) typeAlias(a *TypeAlias) []byte {
	var e enc
	if a.Flags != 6 {
		e.int(1, int(a.Flags))
	}
	e.int(2, w.st.str(a.Name))
	for _, p := range a.TypeParams {
		e.msg(3, w.typeParam(p))
	}
	if a.Underlying != nil {
		e.msg(4, w.typ(a.Underlying))
	}
	if a.Expanded != nil {
		e.msg(6, w.typ(a.Expanded))
	}
	for _, an := range a.Annotations {
		e.msg(8, w.annotation(an))
	}
	w.requirements(&e, a.Requirements)
	return e.b
}

func (w *writer) annotation(a *Annotation) []byte {
	var e enc
	e.int(1, w.st.class(a.Class))
	for _, arg := range a.Args {
		var x enc
		x.int(1, w.st.str(arg.Name))
		x.msg(2, w.annotationValue(arg.Value))
		e.msg(2, x.b)
	}
	return e.b
}

func (w *writer) annotationValue(v AnnotationValue) []byte {
	var e enc
	e.int(1, int(v.Kind))
	switch v.Kind {
	case ValueByte, ValueChar, ValueShort, ValueInt, ValueLong, ValueBoolean:
		e.key(2, wireVarint) // sint64
		e.b = binary.AppendUvarint(e.b, uint64(v.Int<<1^v.Int>>63))
	case ValueFloat:
		e.key(3, wire32)
		e.b = binary.LittleEndian.AppendUint32(e.b, math.Float32bits(float32(v.Float)))
	case ValueDouble:
		e.key(4, wire64)
		e.b = binary.LittleEndian.AppendUint64(e.b, math.Float64bits(v.Float))
	case ValueString:
		e.int(5, w.st.str(v.Str))
	case ValueClass:
		e.int(6, w.st.class(v.Class))
	case ValueEnum:
		e.int(6, w.st.class(v.Class))
		e.int(7, w.st.str(v.Str))
	case ValueAnnotation:
		e.msg(8, w.annotation(v.Ann))
	case ValueArray:
		for _, el := range v.Elems {
			e.msg(9, w.annotationValue(el))
		}
	}
	if v.Unsigned {
		e.int(10, 1) // flags: isUnsigned
	}
	if v.ArrayDims != 0 {
		e.int(11, v.ArrayDims)
	}
	return e.b
}

func (w *writer) param(p *Param) []byte {
	var e enc
	if p.Flags != 0 {
		e.int(1, p.Flags)
	}
	e.int(2, w.st.str(p.Name))
	e.msg(3, w.typ(p.Type))
	if p.Vararg != nil {
		e.msg(4, w.typ(p.Vararg))
	}
	w.annotations(&e, 7, p.Annotations)
	if p.EqualityBound != nil {
		e.msg(9, w.typ(p.EqualityBound))
	}
	return e.b
}

// annotations writes annotations as as field.
func (w *writer) annotations(e *enc, field int, as []*Annotation) {
	if !w.lang.Has("AnnotationsInMetadata") {
		return
	}
	for _, a := range as {
		e.msg(field, w.annotation(a))
	}
}

func (w *writer) typeParam(p *TypeParam) []byte {
	var e enc
	e.int(1, p.ID)
	e.int(2, w.st.str(p.Name))
	e.bool(3, p.Reified)
	if p.Variance != Inv {
		e.int(4, int(p.Variance))
	}
	for _, b := range p.Bounds {
		e.msg(5, w.typ(b))
	}
	if p.OnlyInput {
		e.msg(100, w.annotation(&Annotation{Class: "kotlin/internal/OnlyInputTypes"}))
	}
	for _, an := range p.Annotations {
		e.msg(100, w.annotation(an))
	}
	return e.b
}

// platformType is the capabilities id of a flexible type that is a Java
// platform type.
const platformType = "kotlin.jvm.PlatformType"

func (w *writer) typ(t *Type) []byte {
	var e enc
	if t.Flags != 0 {
		e.int(1, t.Flags)
	}
	for _, a := range t.Args {
		var ae enc
		if a.Proj != Inv {
			ae.int(1, int(a.Proj))
		}
		if a.Type != nil {
			ae.msg(2, w.typ(a.Type))
		}
		e.msg(2, ae.b)
	}
	e.bool(3, t.Nullable)
	if t.Upper != nil {
		e.int(4, w.st.str(platformType))
		e.msg(5, w.typ(t.Upper))
	}
	switch {
	case t.Class != "":
		e.int(6, w.st.class(t.Class))
	case t.Alias != "":
		e.int(12, w.st.class(t.Alias))
	case t.ParamName != "":
		e.int(9, w.st.str(t.ParamName))
	default:
		e.int(7, t.Param)
	}
	if t.Outer != nil {
		e.msg(10, w.typ(t.Outer))
	}
	if t.Abbrev != nil {
		e.msg(13, w.typ(t.Abbrev))
	}
	if t.Raw {
		e.bool(101, true) // JvmProtoBuf.isRaw
	}
	if t.Composable {
		var a enc
		a.int(1, w.st.class("androidx/compose/runtime/Composable"))
		e.msg(100, a.b)
	}
	if t.ExtFunc {
		var a enc
		a.int(1, w.st.class("kotlin/ExtensionFunctionType"))
		e.msg(100, a.b)
	}
	if t.NoInfer {
		var a enc
		a.int(1, w.st.class("kotlin/internal/NoInfer"))
		e.msg(100, a.b)
	}
	if t.Contexts > 0 {
		// @ContextFunctionTypeParams(count = n): an argument whose value
		// is an INT, in zigzag encoding.
		var a, arg, v enc
		a.int(1, w.st.class("kotlin/ContextFunctionTypeParams"))
		v.int(1, 3)
		v.int(2, t.Contexts<<1)
		arg.int(1, w.st.str("count"))
		arg.msg(2, v.b)
		a.msg(2, arg.b)
		e.msg(100, a.b)
	}
	for _, an := range t.Annotations {
		e.msg(100, w.annotation(an))
	}
	return e.b
}

func (c *Contract) empty() bool {
	return len(c.InPlace) == 0 && len(c.Implies) == 0 && len(c.CondReturns) == 0 && len(c.HoldsIn) == 0 && len(c.ResultOf) == 0 && len(c.Returned) == 0
}

// contract encodes a Contract message, as kotlinc's FirContractSerializer
// does: see scope.contractOf.
func (w *writer) contract(ct *Contract) []byte {
	var c enc
	// cond encodes a condition, a disjunction or a conjunction. As
	// kotlinc's serializer, which never mixes and_ and or_arguments in
	// one Expression, a disjunction is its first alternative with the
	// others as or_arguments, (a || b), but one whose first alternative
	// is a conjunction has no condition of its own and all of them as
	// or_arguments, ((a && b) || c); and a conjunction alike, with
	// and_arguments.
	var cond func(im Implies) []byte
	// seq encodes a sequence of alternatives, as field 7, or of parts,
	// as field 6.
	seq := func(field int, ims []Implies, nested func(Implies) bool) []byte {
		var x enc
		rest := ims
		if !nested(ims[0]) {
			x.b, rest = cond(ims[0]), ims[1:]
		}
		for _, im := range rest {
			x.msg(field, cond(im))
		}
		return x.b
	}
	cond = func(im Implies) []byte {
		if len(im.Or) > 0 {
			return seq(7, im.Or, func(alt Implies) bool { return len(alt.And) > 0 })
		}
		if len(im.And) > 0 {
			return seq(6, im.And, func(part Implies) bool { return len(part.Or) > 0 })
		}
		var x enc
		switch {
		case im.Null:
			x.int(1, 2) // null check: p == null
		case im.Is == nil && !im.Holds:
			x.int(1, 3) // negated null check: p != null
		case im.Holds && im.Negated, im.Is != nil && im.Not:
			x.int(1, 1) // negated: !p, or p !is T
		}
		x.int(2, im.Param+1)
		if im.Is != nil {
			x.msg(4, w.typ(im.Is))
		}
		return x.b
	}
	returns := func(eff *enc, r int) {
		switch r {
		case ReturnsNotNull:
			eff.int(1, 2) // RETURNS_NOT_NULL
		default:
			eff.int(1, 0) // RETURNS_CONSTANT
		}
		if r != ReturnsAny && r != ReturnsNotNull {
			var x enc
			x.int(3, r)
			eff.msg(2, x.b)
		}
	}
	for _, im := range ct.Implies {
		var eff enc
		returns(&eff, im.Returns)
		eff.msg(3, cond(im))
		c.msg(1, eff.b)
	}
	for _, im := range ct.CondReturns {
		var eff enc
		returns(&eff, im.Returns)
		eff.msg(3, cond(im))
		eff.int(5, 1) // RETURNS_CONDITION
		c.msg(1, eff.b)
	}
	for _, h := range ct.HoldsIn {
		if len(h.Conds) == 0 {
			continue
		}
		var x, eff enc
		x.int(2, h.Lambda+1)
		eff.msg(2, x.b)
		eff.msg(3, cond(Implies{And: h.Conds}))
		eff.int(5, 2) // HOLDSIN_CONDITION
		c.msg(1, eff.b)
	}
	for _, ip := range ct.InPlace {
		var x, eff enc
		x.int(2, ip.Param+1)
		eff.int(1, 1) // CALLS
		eff.msg(2, x.b)
		if ip.Kind != Unknown {
			eff.int(4, ip.Kind)
		}
		c.msg(1, eff.b)
	}
	for i, ps := range [][]int{ct.ResultOf, ct.Returned} {
		for _, p := range ps {
			var x, eff enc
			x.int(2, p+1)
			eff.int(1, 3+i) // RETURNS_RESULT_OF, RETURNS_PARAMETER
			eff.msg(2, x.b)
			c.msg(1, eff.b)
		}
	}
	return c.b
}
