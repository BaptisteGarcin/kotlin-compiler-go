// JPA's annotations, for the no-arg plugin's preset.
package jakarta.persistence

annotation class Entity
annotation class Embeddable
annotation class MappedSuperclass
@Target(AnnotationTarget.PROPERTY, AnnotationTarget.FIELD, AnnotationTarget.VALUE_PARAMETER) annotation class Id
