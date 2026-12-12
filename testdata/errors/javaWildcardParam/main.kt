fun foo() {
    JavaClass().foo(Any())
    JavaClass().bar(Any()) // ERROR type mismatch
    JavaClass().bar("")
    JavaClass().baz(Any()) // ERROR type mismatch
    JavaClass().baz("")
}
