fun use() {
    ClassWithMembers.field = 1 // ERROR unresolved reference: field
    val x = ClassWithMembers.field // ERROR unresolved reference: field
    ClassWithMembers.visible = x
}
