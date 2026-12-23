class UseStrings : AppStrings

class UseInts : AppInts

class UseLists : AppLists<String>

interface SubInts : AppInts

class UseSubInts : SubInts

class UseOverrides : AppStrings {
    override suspend fun pick(k: Int, z: String): String = "use " + super.pick(k, z)
}

fun main() {
    run {
        app(UseStrings(), "u")
        app(UseInts(), 9)
        app(UseLists(), listOf("v"))
        app(UseSubInts(), 11)
        app(UseOverrides(), "w")
        println(UseInts().same(10) + 1)
        println(UseStrings().defaults("x"))
    }
}
