import org.jspecify.annotations.*;

@NullMarked
public class R<T extends @Nullable Object> {
    public T produce() { return null; }
    public void consume(T t) {}

    public static R<@Nullable String> nullableArg() { return null; }
    public static R<String> arg() { return null; }
    public static R<? super String> lowerResult() { return null; }

    public static R<? extends @Nullable Object> upper = null;
    public static R<? super @Nullable Object> lower = null;
    public static R<?> star = null;
}
