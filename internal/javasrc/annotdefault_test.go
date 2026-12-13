package javasrc

import (
	"reflect"
	"testing"

	"github.com/barteo/kotlin-compiler-go/internal/classfile"
)

func TestAnnotationDefaults(t *testing.T) {
	src := `package p;
public @interface A {
    byte b() default 1;
    int i() default 21212121 + 32323232;
    long j() default 239239;
    float f() default -2.72f;
    double d() default 3.14;
    java.lang.String s() default "fi" + "zz";
    E e() default E.E1;
    int[] ia() default {1, 2,};
    java.lang.String[] one() default "x";
    E[] ea() default {E.E2, E.E3};
    java.lang.Class<?> k() default Number.class;
    int none();
}
enum E { E1, E2, E3 }
`
	f, err := Parse("A.java", src)
	if err != nil {
		t.Fatal(err)
	}
	info, err := NewSet([]*File{f}).Info("p/A")
	if err != nil {
		t.Fatal(err)
	}
	e := func(n string) classfile.ElementValue {
		return classfile.ElementValue{Tag: 'e', Enum: [2]string{"Lp/E;", n}}
	}
	want := map[string]*classfile.ElementValue{
		"b": {Tag: 'B', Const: int64(1)}, "i": {Tag: 'I', Const: int64(53535353)}, "j": {Tag: 'J', Const: int64(239239)},
		"f": {Tag: 'F', Const: float32(-2.72)}, "d": {Tag: 'D', Const: 3.14}, "s": {Tag: 's', Const: "fizz"},
		"e":    ptr(e("E1")),
		"ia":   {Tag: '[', Elems: []classfile.ElementValue{{Tag: 'I', Const: int64(1)}, {Tag: 'I', Const: int64(2)}}},
		"one":  {Tag: '[', Elems: []classfile.ElementValue{{Tag: 's', Const: "x"}}},
		"ea":   {Tag: '[', Elems: []classfile.ElementValue{e("E2"), e("E3")}},
		"k":    {}, // a class literal: there is one
		"none": nil,
	}
	for _, m := range info.Methods {
		w, ok := want[m.Name]
		if !ok {
			continue
		}
		if !reflect.DeepEqual(m.Default, w) {
			t.Errorf("%s: default %+v, want %+v", m.Name, m.Default, w)
		}
	}
}

func ptr[T any](v T) *T { return &v }
