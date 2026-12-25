package demo

import jakarta.persistence.*
import org.springframework.boot.autoconfigure.SpringBootApplication
import org.springframework.boot.context.properties.ConfigurationProperties
import org.springframework.boot.context.properties.EnableConfigurationProperties
import org.springframework.boot.runApplication
import org.springframework.context.annotation.Bean
import org.springframework.context.annotation.Configuration
import org.springframework.data.jpa.repository.JpaRepository
import org.springframework.data.jpa.repository.Query
import org.springframework.http.HttpStatus
import org.springframework.jdbc.core.JdbcTemplate
import org.springframework.scheduling.annotation.Async
import org.springframework.scheduling.annotation.EnableAsync
import org.springframework.stereotype.Service
import org.springframework.transaction.annotation.Transactional
import org.springframework.web.bind.annotation.*
import org.springframework.web.server.ResponseStatusException
import java.util.concurrent.CompletableFuture

@SpringBootApplication
@EnableAsync
@EnableConfigurationProperties(Greeting::class)
class Application

fun main(args: Array<String>) {
    runApplication<Application>(*args)
}

@ConfigurationProperties("greeting")
data class Greeting(val word: String = "Hello", val times: Int = 1)

class Clock(val zone: String)
class Watch(val clock: Clock)

// Its @Bean methods call each other: Spring subclasses it to return the same Clock.
@Configuration
class Clocks {
    @Bean fun clock() = Clock("UTC")
    @Bean fun watch() = Watch(clock())
}

@MappedSuperclass
abstract class Named(var name: String)

@Entity
class Author(name: String, @OneToMany(mappedBy = "author", cascade = [CascadeType.ALL]) val books: MutableList<Book> = mutableListOf()) : Named(name) {
    @Id @GeneratedValue var id: Long? = null
}

// Hibernate subclasses it for the lazy author.books[0].author, and creates it without arguments.
@Entity
class Book(
    val title: String,
    @ManyToOne(fetch = FetchType.LAZY) val author: Author,
    @Embedded val price: Price,
    @Id @GeneratedValue val id: Long? = null,
)

@Embeddable
data class Price(val cents: Int, val currency: String)

data class BookView(val title: String, val author: String, val cents: Int)

interface Authors : JpaRepository<Author, Long>

interface Books : JpaRepository<Book, Long> {
    fun findByTitle(title: String): Book?

    @Query("select b from Book b where b.price.cents < :cents order by b.title")
    fun cheaperThan(cents: Int): List<Book>
}

@Service
class Library(private val authors: Authors, private val books: Books, private val jdbc: JdbcTemplate, private val greeting: Greeting) {
    @Transactional
    fun add(author: String, vararg titles: Pair<String, Int>): Long {
        val a = Author(author)
        for ((title, cents) in titles) a.books += Book(title, a, Price(cents, "EUR"))
        return authors.save(a).id!!
    }

    // Rolled back, if Spring could subclass the class.
    @Transactional
    fun addThenFail(author: String) {
        authors.save(Author(author))
        throw IllegalStateException("no $author")
    }

    @Transactional(readOnly = true)
    fun view(title: String): BookView? = books.findByTitle(title)?.let { BookView(it.title, it.author.name, it.price.cents) }

    @Transactional(readOnly = true)
    fun cheap(cents: Int) = books.cheaperThan(cents).map { it.title }

    fun count(name: String): Int = jdbc.queryForObject("select count(*) from author where name = ?", Int::class.java, name) ?: 0

    // A List<Array<String>> for a Java List<Object[]>.
    fun rename(vararg names: Pair<String, String>): Int =
        jdbc.batchUpdate("update author set name = ? where name = ?", names.map { (old, new) -> arrayOf(new, old) }).sum()

    @Async
    fun greet(name: String): CompletableFuture<String> =
        CompletableFuture.completedFuture("${greeting.word.repeat(greeting.times)} $name from ${Thread.currentThread().name}")
}

@RestController
@RequestMapping("/books")
class BookController(private val library: Library) {
    @GetMapping("/{title}")
    fun book(@PathVariable title: String): BookView =
        library.view(title) ?: throw ResponseStatusException(HttpStatus.NOT_FOUND)

    @GetMapping
    fun cheap(@RequestParam(defaultValue = "1000") below: Int) = library.cheap(below)
}
