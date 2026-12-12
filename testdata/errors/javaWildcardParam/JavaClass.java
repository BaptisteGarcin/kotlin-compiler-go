// A wildcard as a parameter's type, which javac rejects: kotlinc's Java
// model reads ? as Object, and ? extends String and ? super String as
// String.
public class JavaClass {
    public void foo(? x) {}

    public void bar(? extends String y) { }

    public void baz(? super String z) { }
}
