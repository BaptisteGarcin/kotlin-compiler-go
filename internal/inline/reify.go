package inline

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"

	cf "github.com/barteo/kotlin-compiler-go/internal/classfile"
)

// A Template is a class that an inline function's body creates after a
// call of Intrinsics.needClassReification: a lambda or object of the
// standard library whose code operates on the function's reified type
// parameters, as filterIsInstance's { it is R }. Its class file marks
// the operations as an inline body does. kotlinc's inliner copies such a
// class for each call, with the call's type arguments in the marked
// operations; Instantiate does that.
type Template struct {
	Name string // the class's internal name
	data []byte
	// pool are the offsets of the constant pool's entries, by index (0
	// and the second slot of a long or double are unused); poolEnd is
	// where the pool ends.
	pool    []int
	poolEnd int
	ops     []reifiedOp
	// nested are the templates that the class's code creates: after
	// needClassReification calls of its own, at the calls' file offsets,
	// a lambda in a lambda, as an inline function's lambda that a lambda
	// in another inline function copies; and the anonymous classes nested
	// in it (call -1), as an object's continuations and collectors, which
	// kotlinc's inliner copies with it. Each copy creates copies of them,
	// in the order kotlinc numbers them.
	nested []nestedTemplate
	// drop are the file ranges of the suspend members' m$$forInline twins,
	// from which kotlinc's inliner regenerates m, with the lambda it
	// inlines into the class: a copy has none, so kotlinc copies m, whose
	// state machine calls the lambda object the copy holds. methodsAt is
	// the offset of the methods' count.
	drop      [][2]int
	methodsAt int
	// methodsEnd is the offset after the methods.
	methodsEnd int
	// copied are the file offsets of the needClassReification calls
	// before the creation of a class copied already: the class itself or
	// a template that creates it, as a lambda's create() or an object's
	// INSTANCE, or one of nested that another method creates too, as
	// collect and collect$$forInline do. The copy creates the copy of the
	// class, which renaming its constants gives.
	copied []int
	// literals are the String constants, by index, that code loads other
	// than as a marker's type parameter name.
	literals map[int]bool
}

type nestedTemplate struct {
	call int // the file offset of the invokestatic
	t    *Template
}

// Instance is a copy of a template: a class file and its name.
type Instance struct {
	Name string
	Data []byte
}

// reifiedOp is a marked operation in a template's code: the marker,
// three instructions from start, and the operation, which takes a class
// constant at classAt (a class ldc's one-byte index at classAt-1 if
// ldc). A Catch operation's astore takes none: the exception table
// entries of its handler do, at catches. The marker's ldc of the type
// parameter's name takes its String constant's one-byte index at nameAt;
// nullable is set if the name ends in "?".
type reifiedOp struct {
	start, op int // file offsets
	kind      int
	param     string
	nullable  bool
	nameAt    int
	ldc       bool  // a class ldc, whose index is one byte
	catches   []int // a Catch's catch_type fields, as file offsets
}

// LoadTemplates reads the templates of the classes that the body, and
// the private methods it inlines, create after needClassReification
// calls, and those of its Copies, with read, which returns a class file.
func (b *Body) LoadTemplates(read func(class string) ([]byte, error)) error {
	for i, name := range b.reify {
		t, err := loadTemplate(name, read, nil)
		if err != nil {
			return err
		}
		if b.Templates == nil {
			b.Templates = map[int]*Template{}
		}
		b.Templates[i] = t
	}
	for i, name := range b.copy {
		// A class kc can't copy is referred to as it is.
		t, err := loadTemplate(name, read, nil)
		if err != nil || len(t.ops) > 0 {
			continue
		}
		if b.Copies == nil {
			b.Copies = map[int]*Template{}
		}
		b.Copies[i] = t
	}
	b.regens(read)
	for _, sub := range b.Calls {
		if err := sub.LoadTemplates(read); err != nil {
			return err
		}
	}
	return nil
}

// loadTemplate reads a template and the templates it creates. path are
// the templates that create it, which it may create in turn.
func loadTemplate(name string, read func(class string) ([]byte, error), path []string) (*Template, error) {
	if len(path) > 8 {
		return nil, fail("class %s creates templates too deeply", name)
	}
	data, err := read(name)
	if err != nil {
		return nil, err
	}
	t, children, err := readTemplate(name, data)
	if err != nil {
		return nil, err
	}
	path = append(path, name)
	for _, c := range children {
		if slices.Contains(path, c.class) || slices.ContainsFunc(t.nested, func(n nestedTemplate) bool { return n.t.Name == c.class }) {
			t.copied = append(t.copied, c.call)
			continue
		}
		n, err := loadTemplate(c.class, read, path)
		if err != nil {
			return nil, err
		}
		t.nested = append(t.nested, nestedTemplate{call: c.call, t: n})
	}
	return t, nil
}

// nestedRef is a needClassReification call in a template's code, at
// file offset call, before the creation of class.
type nestedRef struct {
	call  int
	class string
}

// readTemplate reads the class file of a class to copy for each call, and
// returns the templates its code creates.
func readTemplate(name string, data []byte) (*Template, []nestedRef, error) {
	t := &Template{Name: name, data: data}
	if len(data) < 10 {
		return nil, nil, fail("class %s is truncated", name)
	}
	n := int(binary.BigEndian.Uint16(data[8:]))
	t.pool = make([]int, n)
	pos := 10
	for i := 1; i < n; i++ {
		if pos >= len(data) {
			return nil, nil, fail("class %s is truncated", name)
		}
		t.pool[i] = pos
		switch tag := data[pos]; tag {
		case 1: // Utf8
			pos += 3 + int(binary.BigEndian.Uint16(data[pos+1:]))
		case 3, 4, 9, 10, 11, 12, 17, 18: // Integer, Float, refs, NameAndType, Dynamic
			pos += 5
		case 5, 6: // Long, Double
			pos += 9
			i++
		case 7, 8, 16, 19, 20: // Class, String, MethodType, Module, Package
			pos += 3
		case 15: // MethodHandle
			pos += 4
		default:
			return nil, nil, fail("class %s has a constant of tag %d", name, tag)
		}
	}
	t.poolEnd = pos
	methods, err := cf.ReadMethods(data)
	if err != nil {
		return nil, nil, err
	}
	if err := t.findTwins(); err != nil {
		return nil, nil, err
	}
	// kotlinc numbers the copies of the classes nested in a template in
	// the order its code creates them, reading a suspend member's
	// m$$forInline in place of m: the methods in that order, each twin
	// before its member.
	var order []*cf.Method
	for _, m := range methods {
		if strings.HasSuffix(m.Name, "$$forInline") {
			continue
		}
		if j := slices.IndexFunc(methods, func(f *cf.Method) bool { return f.Name == m.Name+"$$forInline" && f.Desc == m.Desc }); j >= 0 {
			order = append(order, methods[j])
		}
		order = append(order, m)
	}
	for _, m := range methods {
		if !slices.Contains(order, m) {
			order = append(order, m)
		}
	}
	var nested []nestedRef
	for _, m := range order {
		insns, err := m.Decode()
		if err != nil {
			return nil, nil, err
		}
		for i, in := range insns {
			if (in.Op == cf.LDC || in.Op == cf.LDC_W) && in.Const == cf.ConstString &&
				(i+1 >= len(insns) || insns[i+1].Op != cf.INVOKESTATIC || insns[i+1].Name != "reifiedOperationMarker") {
				if t.literals == nil {
					t.literals = map[int]bool{}
				}
				t.literals[constIndex(m, &in)] = true
			}
			// An anonymous class nested in the template, which kotlinc's
			// inliner copies with it: the copy's code creates the copy.
			if c := created(&in); isNested(name, c) && !slices.ContainsFunc(nested, func(r nestedRef) bool { return r.class == c }) {
				nested = append(nested, nestedRef{call: -1, class: c})
				continue
			}
			if in.Op == cf.INVOKESTATIC && in.Owner == "kotlin/jvm/internal/Intrinsics" && in.Name == "needClassReification" && in.Desc == "()V" {
				var class string
				switch next := &insns[min(i+1, len(insns)-1)]; {
				case i+1 < len(insns) && next.Op == cf.NEW:
					class = next.Class
				case i+1 < len(insns) && next.Op == cf.GETSTATIC && next.Name == "INSTANCE" && next.Desc == "L"+next.Owner+";":
					class = next.Owner
				default:
					return nil, nil, fail("class %s's needClassReification call doesn't precede an object's creation", name)
				}
				nested = append(nested, nestedRef{call: m.CodeOff + in.Off, class: class})
				continue
			}
			if in.Op != cf.INVOKESTATIC || in.Owner != "kotlin/jvm/internal/Intrinsics" || in.Name != "reifiedOperationMarker" {
				continue
			}
			if i < 2 || i+1 >= len(insns) || !isConst(&insns[i-2]) || insns[i-1].Op != cf.LDC || insns[i-1].Const != cf.ConstString {
				return nil, nil, fail("class %s marks a reified operation kc doesn't read", name)
			}
			kind, op := constInt(&insns[i-2]), insns[i+1]
			var catches []int
			if kind == Catch && op.Op == cf.ASTORE {
				// The handlers that start at the marker.
				table := m.CodeOff + len(m.Code) + 2
				for k, h := range m.Handlers {
					if h.Handler == insns[i-2].Off {
						catches = append(catches, table+8*k+6)
					}
				}
				if catches == nil {
					return nil, nil, fail("class %s marks a catch block that no handler starts", name)
				}
			} else if want, ok := reifiedOps[kind]; !ok || op.Op != want && !(want == cf.LDC && op.Op == cf.LDC_W) {
				return nil, nil, fail("class %s has a reified operation kc doesn't support (%d)", name, kind)
			}
			t.ops = append(t.ops, reifiedOp{
				start: m.CodeOff + insns[i-2].Off, op: m.CodeOff + op.Off, kind: kind,
				param: trimNullable(insns[i-1].Str), nullable: strings.HasSuffix(insns[i-1].Str, "?"),
				nameAt: m.CodeOff + insns[i-1].Off + 1, ldc: op.Op == cf.LDC, catches: catches,
			})
		}
	}
	return t, nested, nil
}

// findTwins sets t.methodsAt and t.drop: the ranges of the method_info
// structures of the methods named m$$forInline whose member m the class
// has.
func (t *Template) findTwins() error {
	data, pos := t.data, t.poolEnd
	u2 := func() int {
		if pos+2 > len(data) {
			pos = len(data) + 1
			return 0
		}
		v := int(binary.BigEndian.Uint16(data[pos:]))
		pos += 2
		return v
	}
	attrs := func() {
		for range u2() {
			pos += 2
			if pos+4 > len(data) {
				pos = len(data) + 1
				return
			}
			pos += 4 + int(binary.BigEndian.Uint32(data[pos:]))
		}
	}
	utf8 := func(i int) string {
		if i <= 0 || i >= len(t.pool) || t.pool[i] == 0 || data[t.pool[i]] != 1 {
			return ""
		}
		at := t.pool[i]
		return string(data[at+3 : at+3+int(binary.BigEndian.Uint16(data[at+1:]))])
	}
	pos += 6 // access, this, super
	pos += 2 * u2()
	for range u2() { // fields
		pos += 6
		attrs()
	}
	t.methodsAt = pos
	type info struct {
		name, desc string
		start, end int
	}
	var ms []info
	for range u2() {
		start := pos
		pos += 2
		name, desc := utf8(u2()), utf8(u2())
		attrs()
		ms = append(ms, info{name, desc, start, pos})
	}
	t.methodsEnd = pos
	if pos > len(data) {
		return fail("class %s is truncated", t.Name)
	}
	for _, m := range ms {
		member, ok := strings.CutSuffix(m.name, "$$forInline")
		if ok && slices.ContainsFunc(ms, func(o info) bool { return o.name == member && o.desc == m.desc }) {
			t.drop = append(t.drop, [2]int{m.start, m.end})
		}
	}
	return nil
}

// created returns the class whose object in creates, by new or as its
// INSTANCE, or "".
func created(in *cf.Insn) string {
	switch {
	case in.Op == cf.NEW:
		return in.Class
	case in.Op == cf.GETSTATIC && in.Name == "INSTANCE" && in.Desc == "L"+in.Owner+";":
		return in.Owner
	}
	return ""
}

// isNested reports whether class is an anonymous class nested in the
// class outer, as kotlinc's inliner tells: outer$...$N, as a member's
// continuation outer$emit$1 too.
func isNested(outer, class string) bool {
	rest, ok := strings.CutPrefix(class, outer+"$")
	if !ok {
		return false
	}
	_, err := strconv.Atoi(rest[strings.LastIndex(rest, "$")+1:])
	return err == nil
}

// constIndex returns the constant pool index that ldc or ldc_w in takes.
func constIndex(m *cf.Method, in *cf.Insn) int {
	if in.Op == cf.LDC {
		return int(m.Code[in.Off+1])
	}
	return int(binary.BigEndian.Uint16(m.Code[in.Off+1:]))
}

func trimNullable(s string) string {
	if len(s) > 0 && s[len(s)-1] == '?' {
		return s[:len(s)-1]
	}
	return s
}

// Params returns the reified type parameters that the template's
// operations use.
func (t *Template) Params() []string {
	var out []string
	for _, op := range t.ops {
		out = append(out, op.param)
	}
	for _, n := range t.nested {
		out = append(out, n.t.Params()...)
	}
	return out
}

// Reifiable reports whether a copy with classes keeps marked operations:
// whether classes has, for a type parameter of its operations or those of
// its nested templates, a reified type parameter of the copier, "?S" for
// S, whose own copies the copier's copiers make.
func (t *Template) Reifiable(classes map[string]string) bool {
	for _, op := range t.ops {
		if strings.HasPrefix(classes[op.param], "?") {
			return true
		}
	}
	return slices.ContainsFunc(t.nested, func(n nestedTemplate) bool { return n.t.Reifiable(classes) })
}

// Instantiate returns a copy of the template's class file named name,
// whose marked operations use the classes of the type arguments, by the
// type parameters' names (internal names, or descriptors of arrays). The
// markers become nops, so the code keeps its offsets and its frames. Its
// generic signatures name the type arguments of sigs, by the type
// parameters' names, in place of the parameters: the superclass
// TypeReference<T> of an object : TypeReference<T>() {} becomes the
// TypeReference<Msg> that reflection reads.
//
// A class "?S" is a reified type parameter S of the copier, as kotlinc's
// inliner copies a template into an inline function with reified type
// parameters: the operation keeps its marker, which names S, and the copy
// creates its nested templates that use S after needClassReification
// calls, so that the copier's copiers copy it in turn.
//
// A class with a "?" after it is a nullable type argument, String?: its
// type checks, as a marked T? one, are true for null too. names are the
// Kotlin names of the non-null type arguments, kotlin.String, by the type
// parameters' names: a cast to one throws a NullPointerException for null,
// "null cannot be cast to non-null type kotlin.String", as kotlinc's
// reifier has it.
//
// renames are the names of the copies that the copier created before, by
// the classes' names: a class can take another's object.
func (t *Template) Instantiate(name string, classes, sigs, names, renames map[string]string) ([]Instance, error) {
	return t.instantiate(name, classes, sigs, names, renames)
}

// instantiate copies the template as name, with the classes that renames
// maps renamed in its constants, and its nested templates, which it
// creates instead, as name$1, name$2 and so on.
func (t *Template) instantiate(name string, classes, sigs, names map[string]string, renames map[string]string) ([]Instance, error) {
	if renames = maps.Clone(renames); renames == nil {
		renames = map[string]string{}
	}
	t.rename(name, renames)
	var out []Instance
	for _, n := range t.nested {
		ins, err := n.t.instantiate(renames[n.t.Name], classes, sigs, names, renames)
		if err != nil {
			return nil, err
		}
		out = append(out, ins...)
	}
	data, err := t.instantiate1(name, classes, sigs, names, renames)
	if err != nil {
		return nil, err
	}
	return append([]Instance{{Name: name, Data: data}}, out...), nil
}

// rename adds the names of the copies of the template, as name, and of
// its nested ones, at any depth, to renames: a class can refer to one
// that a lambda in it creates, by the type of the lambda's result.
func (t *Template) rename(name string, renames map[string]string) {
	renames[t.Name] = name
	for i, n := range t.nested {
		n.t.rename(name+"$"+strconv.Itoa(i+1), renames)
	}
}

func (t *Template) instantiate1(name string, classes, sigs, names map[string]string, renames map[string]string) ([]byte, error) {
	data := t.data
	dotted := map[string]string{}
	for old, n := range renames {
		dotted[strings.ReplaceAll(old, "/", ".")] = strings.ReplaceAll(n, "/", ".")
	}
	// The markers' names of operations on the copier's reified type
	// parameters: their String constants, which only markers load, refer
	// to new Utf8 constants; the others' markers load new constants.
	count := len(t.pool)
	var added bytes.Buffer
	repoint := map[int]int{} // String constant -> new Utf8
	fresh := map[int]int{}   // marker's name offset -> new String
	utf8s := map[string]int{}
	utf8 := func(s string) int {
		if i, ok := utf8s[s]; ok {
			return i
		}
		added.Write([]byte{1, byte(len(s) >> 8), byte(len(s))})
		added.WriteString(s)
		utf8s[s] = count
		count++
		return count - 1
	}
	// The messages of the casts' null checks, first, for ldc's one-byte
	// index: Strings, each before its Utf8.
	messages := map[string]int{}
	for _, op := range t.ops {
		n, ok := names[op.param]
		if op.kind != As || op.nullable || !ok || messages[op.param] != 0 || strings.HasPrefix(classes[op.param], "?") {
			continue
		}
		msg := "null cannot be cast to non-null type " + n
		added.Write([]byte{8, byte((count + 1) >> 8), byte(count + 1)})
		added.Write([]byte{1, byte(len(msg) >> 8), byte(len(msg))})
		added.WriteString(msg)
		messages[op.param] = count
		count += 2
	}
	for _, op := range t.ops {
		cls := classes[op.param]
		param, ok := strings.CutPrefix(cls, "?")
		if !ok {
			continue
		}
		if op.nullable && !strings.HasSuffix(param, "?") {
			param += "?"
		}
		str := int(data[op.nameAt])
		if !t.literals[str] {
			repoint[str] = utf8(param)
			continue
		}
		u := utf8(param)
		added.Write([]byte{8, byte(u >> 8), byte(u)})
		if count > 0xFF {
			return nil, fmt.Errorf("class %s: no one-byte constant for reified type parameter %s", name, param)
		}
		fresh[op.nameAt] = count
		count++
	}
	var pool bytes.Buffer
	for i := 1; i < len(t.pool); i++ {
		start := t.pool[i]
		if start == 0 {
			continue // the second slot of a long or double
		}
		end := t.poolEnd
		for j := i + 1; j < len(t.pool); j++ {
			if t.pool[j] != 0 {
				end = t.pool[j]
				break
			}
		}
		e := data[start:end]
		if e[0] == 1 {
			s := e[3:]
			if n, ok := renames[string(s)]; ok {
				s = []byte(n)
			} else if n, ok := dotted[string(s)]; ok {
				s = []byte(n) // a suspend lambda's @DebugMetadata(c = ...)
			} else {
				// Descriptors and signatures, generic ones too.
				for old, n := range renames {
					for _, end := range []string{";", "<"} {
						if oldDesc := []byte("L" + old + end); bytes.Contains(s, oldDesc) {
							s = bytes.ReplaceAll(s, oldDesc, []byte("L"+n+end))
						}
					}
				}
				s = substVars(s, sigs)
			}
			e = append([]byte{1, byte(len(s) >> 8), byte(len(s))}, s...)
		} else if u, ok := repoint[i]; ok {
			e = []byte{8, byte(u >> 8), byte(u)}
		}
		pool.Write(e)
	}
	pool.Write(added.Bytes())
	// The classes of the operations, as new constants, and
	// Objects.isNull for the checks of nullable types and
	// Intrinsics.checkNotNull for the casts to non-null ones.
	index := map[string]int{}
	isNull, checkMsg, check := 0, 0, 0
	methodref := func(class, name, desc string) int {
		for _, u := range []string{class, name, desc} {
			pool.Write([]byte{1, byte(len(u) >> 8), byte(len(u))})
			pool.WriteString(u)
		}
		pool.Write([]byte{7, byte(count >> 8), byte(count)})
		pool.Write([]byte{12, byte((count + 1) >> 8), byte(count + 1), byte((count + 2) >> 8), byte(count + 2)})
		pool.Write([]byte{10, byte((count + 3) >> 8), byte(count + 3), byte((count + 4) >> 8), byte(count + 4)})
		count += 6
		return count - 1
	}
	for _, op := range t.ops {
		cls, ok := classes[op.param]
		if !ok {
			return nil, fmt.Errorf("no type argument for reified type parameter %s", op.param)
		}
		if strings.HasPrefix(cls, "?") {
			continue
		}
		cls, nullable := strings.CutSuffix(cls, "?")
		if op.kind == Is && (nullable || op.nullable) && isNull == 0 {
			isNull = methodref("java/util/Objects", "isNull", "(Ljava/lang/Object;)Z")
		}
		if m := messages[op.param]; op.kind == As && m != 0 {
			if m <= 0xFF && checkMsg == 0 {
				checkMsg = methodref("kotlin/jvm/internal/Intrinsics", "checkNotNull", "(Ljava/lang/Object;Ljava/lang/String;)V")
			} else if m > 0xFF && check == 0 {
				check = methodref("kotlin/jvm/internal/Intrinsics", "checkNotNull", "(Ljava/lang/Object;)V")
			}
		}
		if _, ok := index[cls]; ok {
			continue
		}
		pool.Write([]byte{1, byte(len(cls) >> 8), byte(len(cls))})
		pool.WriteString(cls)
		pool.Write([]byte{7, byte(count >> 8), byte(count)})
		index[cls] = count + 1
		count += 2
	}
	// The methods for as? casts, by class: see safeCast.
	safe := map[string]int{}
	var methods []byte
	for _, op := range t.ops {
		cls, _ := strings.CutSuffix(classes[op.param], "?")
		if op.kind != SafeAs || strings.HasPrefix(cls, "?") || safe[cls] != 0 {
			continue
		}
		if op.op-op.start != 6 || data[op.op] != cf.CHECKCAST {
			return nil, fmt.Errorf("class %s: a safe cast kc can't reify", name)
		}
		u := count + 1 // methodref's name, descriptor
		safe[cls] = methodref(name, "safeAs$"+strconv.Itoa(len(safe)), "(Ljava/lang/Object;)Ljava/lang/Object;")
		for _, s := range []string{"Code", "StackMapTable"} {
			pool.Write([]byte{1, 0, byte(len(s))})
			pool.WriteString(s)
		}
		methods = append(methods, safeCast(u, count, index[cls])...)
		count += 2
	}
	if count > 0xFFFF {
		return nil, fmt.Errorf("class %s: constant pool overflow", name)
	}
	out := append([]byte(nil), data[:8]...)
	out = binary.BigEndian.AppendUint16(out, uint16(count))
	out = append(out, pool.Bytes()...)
	shift := len(out) - t.poolEnd
	out = append(out, data[t.poolEnd:]...)
	for _, op := range t.ops {
		if strings.HasPrefix(classes[op.param], "?") {
			if s, ok := fresh[op.nameAt]; ok {
				out[op.nameAt+shift] = byte(s)
			}
			continue // the marker stays, for the copier's copiers
		}
		cls, nullable := strings.CutSuffix(classes[op.param], "?")
		idx := index[cls]
		start, at := op.start+shift, op.op+shift
		if op.kind == Is && (nullable || op.nullable) {
			// x is C?: x == null || x is C, without branches, in the bytes of
			// the marker and the instanceof.
			if op.op-op.start != 6 || data[op.op] != cf.INSTANCEOF {
				return nil, fmt.Errorf("class %s: a nullable type check kc can't reify", name)
			}
			copy(out[start:], []byte{
				cf.DUP, cf.INVOKESTATIC, byte(isNull >> 8), byte(isNull),
				cf.SWAP, cf.INSTANCEOF, byte(idx >> 8), byte(idx), cf.IOR,
			})
			continue
		}
		if m := messages[op.param]; op.kind == As && m != 0 {
			// x as C, of a non-null type: a null check first, in the bytes
			// of the marker, as kc's casts check (see checkCastNotNull).
			if op.op-op.start != 6 || data[op.op] != cf.CHECKCAST {
				return nil, fmt.Errorf("class %s: a cast kc can't reify", name)
			}
			seq := []byte{cf.DUP, cf.LDC, byte(m), cf.INVOKESTATIC, byte(checkMsg >> 8), byte(checkMsg)}
			if m > 0xFF {
				// No one-byte index for the message: the check without it.
				seq = []byte{cf.DUP, cf.INVOKESTATIC, byte(check >> 8), byte(check), cf.NOP, cf.NOP}
			}
			copy(out[start:], seq)
			binary.BigEndian.PutUint16(out[at+1:], uint16(idx))
			continue
		}
		for k := start; k < at; k++ {
			out[k] = cf.NOP
		}
		if op.kind == SafeAs {
			// The marker's bytes call the method that gives null for a
			// value of another class, before the checkcast.
			out[start] = cf.INVOKESTATIC
			binary.BigEndian.PutUint16(out[start+1:], uint16(safe[cls]))
		}
		if op.kind == Catch {
			for _, c := range op.catches {
				binary.BigEndian.PutUint16(out[c+shift:], uint16(idx))
			}
			continue
		}
		if op.ldc {
			// ldc's index is one byte: an ldc_w in its place takes the
			// marker's last byte.
			at--
			out[at] = cf.LDC_W
		}
		binary.BigEndian.PutUint16(out[at+1:], uint16(idx))
	}
	// The needClassReification calls, whose classes are copied, but for
	// those of the copies that the copier's copiers copy again.
	var calls []int
	if !t.Reifiable(classes) {
		calls = slices.Clone(t.copied)
	}
	for _, n := range t.nested {
		if !n.t.Reifiable(classes) {
			calls = append(calls, n.call)
		}
	}
	for _, call := range calls {
		if call < 0 {
			continue // a nested class created without a call
		}
		for k := call + shift; k < call+shift+3; k++ {
			out[k] = cf.NOP
		}
	}
	// The methods for as? casts, and the twins, last first.
	if len(t.drop) > 0 || len(safe) > 0 {
		at := t.methodsAt + shift
		binary.BigEndian.PutUint16(out[at:], binary.BigEndian.Uint16(out[at:])+uint16(len(safe))-uint16(len(t.drop)))
		out = slices.Insert(out, t.methodsEnd+shift, methods...)
		for _, r := range slices.Backward(t.drop) {
			out = slices.Delete(out, r[0]+shift, r[1]+shift)
		}
	}
	return out, nil
}

// safeCast returns the method_info of the method that an as? of a copy's
// type argument calls, which returns its argument if that is of the class,
// constant cls, and null if not: kotlinc's instanceof and branch don't fit
// in the bytes of the marker, and a method leaves the frames of the code
// around it as they are. The constants of its name and descriptor are name
// and name+1, and code and code+1 those of "Code" and "StackMapTable".
func safeCast(name, code, cls int) []byte {
	u2 := func(b []byte, vs ...int) []byte {
		for _, v := range vs {
			b = binary.BigEndian.AppendUint16(b, uint16(v))
		}
		return b
	}
	body := []byte{ // 0x2A is aload_0
		0x2A, cf.INSTANCEOF, byte(cls >> 8), byte(cls),
		cf.IFEQ, 0, 5, // to aconst_null
		0x2A, cf.ARETURN,
		cf.ACONST_NULL, cf.ARETURN,
	}
	attr := u2(nil, 1, 1) // max_stack, max_locals
	attr = binary.BigEndian.AppendUint32(attr, uint32(len(body)))
	attr = append(attr, body...)
	attr = u2(attr, 0, 1, code+1, 0, 3, 1) // no handlers; a StackMapTable of one frame
	attr = append(attr, 9)                 // same_frame at the aconst_null
	m := u2(nil, cf.AccPrivate|cf.AccStatic|cf.AccSynthetic, name, name+1, 1, code)
	m = binary.BigEndian.AppendUint32(m, uint32(len(attr)))
	return append(m, attr...)
}

// substVars replaces the type variables of signature s that sigs has, TT;
// for type parameter T, with their signatures. A type variable follows
// the start or a character that ends or opens a type, unlike a class's
// name, which follows a package's slash or another letter.
func substVars(s []byte, sigs map[string]string) []byte {
	if len(sigs) == 0 || !bytes.Contains(s, []byte{';'}) {
		return s
	}
	var out []byte
	for i := 0; i < len(s); i++ {
		if s[i] == 'T' && (i == 0 || strings.IndexByte("();<>[+-:*", s[i-1]) >= 0) {
			if end := bytes.IndexByte(s[i:], ';'); end > 0 {
				if sig, ok := sigs[string(s[i+1:i+end])]; ok {
					if out == nil {
						out = append([]byte(nil), s[:i]...)
					}
					out = append(out, sig...)
					i += end
					continue
				}
			}
		}
		if out != nil {
			out = append(out, s[i])
		}
	}
	if out == nil {
		return s
	}
	return out
}
