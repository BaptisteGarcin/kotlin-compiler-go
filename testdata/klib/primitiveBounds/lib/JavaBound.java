package lib;

public class JavaBound<T extends Integer> {
    public T value;
    public JavaBound(T value) { this.value = value; }
    public T get() { return value; }
    public void set(T t) { value = t; }
    public static <U extends Integer> U id(U u) { return u; }
}
