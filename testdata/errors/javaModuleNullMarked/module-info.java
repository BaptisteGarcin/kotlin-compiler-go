import org.jspecify.annotations.NullMarked;

@NullMarked
module marked {
    requires java9_annotations;
    requires kotlin.stdlib;
    exports mod;
}
