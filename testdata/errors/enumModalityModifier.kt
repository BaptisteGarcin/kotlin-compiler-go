// A misplaced modality modifier on an enum class is K2's modality: a
// nested class may extend a sealed, open or abstract enum class, whose
// constructor is still private to it.
sealed enum class E1 { // ERROR modifier 'sealed' is not applicable to 'enum class'
    A;
    class D : E1()
}

open enum class E2 { // ERROR modifier 'open' is not applicable to 'enum class'
    A;
    class D : E2()
}

enum class E4 {
    A;
    class D : E4() // ERROR this type is final
}

class Out : E1() // ERROR cannot access 'constructor()': it is private in 'E1'
