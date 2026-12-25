package demo

import org.junit.jupiter.api.Assertions.*
import org.junit.jupiter.api.BeforeEach
import org.junit.jupiter.api.Test
import org.springframework.aop.support.AopUtils
import org.springframework.beans.factory.annotation.Autowired
import org.springframework.boot.test.context.SpringBootTest
import org.springframework.boot.test.web.server.LocalServerPort
import java.net.URI
import java.net.http.HttpClient
import java.net.http.HttpRequest
import java.net.http.HttpResponse.BodyHandlers

@SpringBootTest(webEnvironment = SpringBootTest.WebEnvironment.RANDOM_PORT, properties = ["greeting.word=Hi", "greeting.times=2"])
class ApplicationTest(@Autowired val library: Library, @Autowired val authors: Authors, @Autowired val clock: Clock, @Autowired val watch: Watch) {
    @LocalServerPort var port = 0

    @BeforeEach fun fill() {
        authors.deleteAll()
        library.add("Ada", "Notes" to 900, "Engine" to 1500, "Bernoulli" to 300)
    }

    private fun get(path: String) = HttpClient.newHttpClient().send(HttpRequest.newBuilder(URI("http://localhost:$port$path")).build(), BodyHandlers.ofString())

    @Test fun `configuration classes are proxied`() = assertSame(clock, watch.clock)

    @Test fun `services are proxied by class`() = assertTrue(AopUtils.isCglibProxy(library))

    @Test fun `entities are read back`() {
        assertEquals(BookView("Notes", "Ada", 900), library.view("Notes"))
        assertEquals(listOf("Bernoulli", "Notes"), library.cheap(1000))
    }

    @Test fun `a failed transaction is rolled back`() {
        assertThrows(IllegalStateException::class.java) { library.addThenFail("Bob") }
        assertEquals(0, library.count("Bob"))
        assertEquals(1, library.count("Ada"))
    }

    @Test fun `a batch of arrays is written`() {
        assertEquals(1, library.rename("Ada" to "Grace", "Bob" to "Rob"))
        assertEquals(1, library.count("Grace"))
    }

    @Test fun `async methods run elsewhere`() {
        val said = library.greet("Ada").get()
        assertTrue(said.startsWith("HiHi Ada from ") && !said.endsWith(Thread.currentThread().name), said)
    }

    @Test fun `the web layer answers`() {
        assertEquals("""{"title":"Engine","author":"Ada","cents":1500}""", get("/books/Engine").body())
        assertEquals("""["Bernoulli"]""", get("/books?below=500").body())
        assertEquals(404, get("/books/Nothing").statusCode())
    }
}
