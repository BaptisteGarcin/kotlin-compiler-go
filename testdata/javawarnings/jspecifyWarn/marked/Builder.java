package marked;

public interface Builder<B extends Builder<B>> {
    B name(String name);
    String build();
}
