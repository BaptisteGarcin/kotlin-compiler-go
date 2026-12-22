package classfile

// ParamName is a parameter's entry of the MethodParameters attribute:
// its name and flags, AccSynthetic or AccMandated.
type ParamName struct {
	Name  string
	Flags uint16
}

// AccMandated is the flag of a parameter the language asks for without
// the source writing it, an inner class constructor's outer instance.
const AccMandated = 0x8000

// NameParams sets the entries of the method's first parameters in its
// MethodParameters attribute, where those its code's locals give aren't
// kotlinc's or it has no code. An empty name leaves a parameter to its
// local.
func (m MemberRef) NameParams(names ...ParamName) { m.m.paramNames = names }

// appendMethodParameters appends the MethodParameters attribute of method
// m and returns how many attributes it appended: as kotlinc, none for a
// synthetic method or one without parameters. A parameter has the name
// NameParams gives it, or its local's in the code, which is the name
// kotlinc gives both. One without a name is written without one, which
// reflection reads as arg0: the attribute has to list each parameter of
// the descriptor, or reflection rejects it.
func (c *Class) appendMethodParameters(b []byte, m *member) ([]byte, int) {
	if m.access&AccSynthetic != 0 || len(m.descriptor) == 0 || m.descriptor[0] != '(' {
		return b, 0
	}
	ps := DescParams(m.descriptor)
	if len(ps) == 0 || len(ps) > 255 {
		return b, 0
	}
	b, at := beginAttr(b)
	b = append(b, byte(len(ps)))
	slot := 0
	if m.access&AccStatic == 0 {
		slot = 1
	}
	for i, d := range ps {
		var p ParamName
		if i < len(m.paramNames) {
			p = m.paramNames[i]
		}
		if p.Name == "" && m.code != nil {
			p.Name = m.code.paramName(slot)
		}
		slot++
		if d == "J" || d == "D" {
			slot++
		}
		var name uint16
		if p.Name != "" {
			name = c.Utf8(p.Name)
		}
		b = u2(u2(b, name), p.Flags)
	}
	endAttr(b, at, c.Utf8("MethodParameters"))
	return b, 1
}
