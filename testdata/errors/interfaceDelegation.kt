open class Base
interface I

interface A : I by object : I {} // ERROR delegation cannot be used in interfaces
interface B : Base by Base() // ERROR delegation is supported only for interfaces
interface C : I by d { // ERROR cannot access '<this>' before the instance has been initialized
    val d: I
}
