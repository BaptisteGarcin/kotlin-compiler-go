import java.util.List;
import java.util.function.Consumer;
import org.jetbrains.annotations.Unmodifiable;

public class Bounded<T extends @Unmodifiable List<String>> {
    public T getT() { return null; }

    public static void each(Consumer<@Unmodifiable List<String>> arg) {}
}
