import java.util.List;

public interface GBase<T> {
    void delete(T s);
    void list(List<T> s);
    void arr(String[] s);
}
