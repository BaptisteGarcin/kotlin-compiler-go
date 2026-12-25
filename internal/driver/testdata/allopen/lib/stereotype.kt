// Spring's annotations, as far as the all-open plugin's presets need them.
package org.springframework.stereotype

annotation class Component

@Component annotation class Service

@Service open class LibraryService { fun hi() = "hi" }
