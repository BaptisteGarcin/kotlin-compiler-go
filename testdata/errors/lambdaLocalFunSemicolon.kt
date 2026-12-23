// A local function with an expression body takes the ';' after it, in a
// lambda as in a block: what follows on the line needs another.
fun run(f: () -> Unit) = f()

fun main() {
    run { fun a() = 1; ; a() }
    run {
        fun b() = 2;
        b()
        fun c() {}; c()
    }
    run { fun d() = 3; }
    run { fun e() = 4; e() } // ERROR Unexpected tokens (use ';' to separate expressions on the same line)
}
