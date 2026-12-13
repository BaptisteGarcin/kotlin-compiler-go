// kotlinc: -XXLanguage:+FullValueClasses
// Full value classes (FullValueClasses): a value class without @JvmInline
// is an ordinary class of any number of properties, with structural
// equals, hashCode and toString, which may be abstract or sealed.

@JvmInline
value class Meters(val m: Int)

value class Point(val x: Int, val y: Int) {
    fun plus(o: Point) = Point(x + o.x, y + o.y)
}

value class Segment(val from: Point, val to: Point, val len: Meters)

val log = mutableListOf<String>()

abstract value class Shape(name: String) {
    abstract val sides: Int

    init {
        log += "Shape($name, sides=$sides)"
    }

    fun describe() = "$sides sides"
}

sealed value class Polygon(name: String) : Shape(name)

value class Triangle(override val sides: Int, val side: Double) : Polygon("triangle") {
    init {
        log += "Triangle($side)"
    }
}

value class Square(val side: Double) : Polygon("square") {
    override val sides get() = 4
}

class Circle(val r: Double) : Shape("circle") {
    override val sides get() = 0
}

value object Origin {
    val point get() = Point(0, 0)
}

value class Custom(val a: Int, val b: Int) {
    override fun equals(other: Any?) = other is Custom && a + b == other.a + other.b
    override fun hashCode() = a + b
}

fun area(p: Polygon): String = when (p) {
    is Triangle -> "triangle ${p.side}"
    is Square -> "square ${p.side * p.side}"
}

fun main() {
    val p = Point(1, 2)
    println(p)
    println(p == Point(1, 2))
    println(p != Point(2, 1))
    println(p.hashCode() == Point(1, 2).hashCode())
    println(p.plus(Point(3, 4)))
    val s = Segment(p, Point(5, 6), Meters(7))
    println(s)
    println(s == Segment(Point(1, 2), Point(5, 6), Meters(7)))
    println(s.len.m)
    val t = Triangle(3, 1.5)
    println(log)
    println(t.describe())
    println(area(t))
    println(area(Square(2.0)))
    println(Circle(1.0) == Circle(1.0))
    println(Circle(1.0).describe())
    println(Origin)
    println(Origin.point)
    println(Origin == Origin)
    println(Custom(1, 3) == Custom(2, 2))
    println(Custom(1, 3))
    val (x, y) = p
    println(x + y)
    val points: List<Any> = listOf(Point(1, 1), Point(1, 1), Origin)
    println(points.toSet().size)
}
