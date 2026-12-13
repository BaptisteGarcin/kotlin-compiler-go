// An extension called in a builder's lambda on the builder, whose
// receiver's type argument the other calls infer as another type: as in
// K2, the call is inapplicable, and the type argument doesn't fit.
class TargetType
class DifferentType

class Buildee<TV> {
    fun setTypeVariable(value: TV) {}
}

fun Buildee<TargetType>.consumeBuildeeReceiver() {}

fun <PTV> build(instructions: Buildee<PTV>.() -> Unit): Buildee<PTV> = Buildee<PTV>().apply(instructions)

fun test() {
    build {
        setTypeVariable(DifferentType())
        consumeBuildeeReceiver() // ERROR actual type is 'DifferentType', but 'TargetType' was expected
    }
}
