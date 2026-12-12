package p;

// A Java class's private and package-private methods, which a Kotlin
// subclass in another package doesn't inherit.
public class J {
    public static class C {
        private void sam(Sam sam) {}
        private static void st() {}
        void pkg(int x) {}
        public void pub() {}
    }

    public interface Sam {
        void sam();
    }
}
