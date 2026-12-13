package io.github.barteo.kc

import java.io.File
import java.io.IOException
import java.lang.invoke.MethodHandle
import java.lang.invoke.MethodHandles
import java.lang.invoke.MethodType
import java.lang.reflect.InvocationTargetException
import java.net.URL
import java.nio.file.Files
import java.nio.file.Path
import java.security.ProtectionDomain
import java.util.AbstractMap
import java.util.concurrent.ConcurrentHashMap

/**
 * The entry point of libkc (cmd/libkc in kotlin-compiler-go).
 *
 * The library is loaded from the path in the system property `kc.lib`; or else from this class
 * loader's class path, where the jar of `io.github.barteo.kc:libkc:<version>:natives-<os>-<arch>`
 * has it, copied to a cache directory ([KcLibrary]); or else as `kc` from `java.library.path`.
 * That is once in a JVM: by [KcBridge], which the first class loader to initialize this class
 * sets up and every other one shares. So this class works in any number of class loaders, alive
 * together or one after another. They must name the same library: the same file for `kc.lib`,
 * the same content (SHA-256) from the class path. A JVM holds one libkc. Initializing this class
 * also checks that the library's ABI version is the one this class was written for.
 *
 * [KcBridge] stays Java, and this object names it only by its constants, which the compiler
 * inlines, and by reflection: a reference to the class would load it in this class loader.
 */
object KcNative {
    /** The ABI version this class expects; internal/kcabi.Version on the Go side. */
    const val ABI_VERSION = "kc-aa/0"

    const val OP_VERSION = 1
    const val OP_ECHO = 2
    const val OP_PANIC = 3

    private val CALL: MethodHandle
    private val AT_UNLOAD: MutableMap<Long, Map.Entry<Int, ByteArray>>

    init {
        try {
            val bridge = bridge()
            val lookup = MethodHandles.publicLookup()
            CALL = lookup.findStatic(
                bridge, "call",
                MethodType.methodType(ByteArray::class.java, Int::class.java, ByteArray::class.java, IntArray::class.java),
            )
            val loader = KcNative::class.java.classLoader
            if (loader == null) {
                AT_UNLOAD = ConcurrentHashMap()
            } else {
                @Suppress("UNCHECKED_CAST")
                AT_UNLOAD = lookup.findStatic(bridge, "track", MethodType.methodType(Map::class.java, Any::class.java))
                    .invoke(loader as Any) as MutableMap<Long, Map.Entry<Int, ByteArray>>
            }
        } catch (e: InvocationTargetException) {
            val cause = e.cause
            if (cause is Error) {
                throw cause
            }
            throw setUpFailed(cause)
        } catch (e: RuntimeException) {
            throw e
        } catch (e: Error) {
            throw e
        } catch (e: Throwable) {
            throw setUpFailed(e)
        }
        val v = String(call(OP_VERSION, ByteArray(0)), Charsets.UTF_8)
        if (v != ABI_VERSION) {
            throw UnsatisfiedLinkError("libkc has ABI $v, expected $ABI_VERSION")
        }
    }

    private fun setUpFailed(cause: Throwable?): Error =
        UnsatisfiedLinkError("can't set up libkc: $cause").apply { initCause(cause) }

    /**
     * Returns the JVM's [KcBridge], which isn't this class loader's: the one whose thread runs,
     * or else a new one, which loads the library.
     */
    private fun bridge(): Class<*> {
        var path: String? = System.getProperty("kc.lib")
        var id = "java.library.path"
        if (path != null) {
            val f = File(path).canonicalFile
            path = f.path
            id = "$path ${f.length()} ${f.lastModified()}"
        } else {
            val found = KcLibrary.find(KcNative::class.java.classLoader)
            if (found != null) {
                path = found.path.toString()
                id = "sha256:${found.sha256}"
            }
        }
        // A string literal is one object in a JVM, whichever class loader's class names it.
        synchronized(KcBridge.NAME) {
            val bridge = running() ?: define().also {
                it.getMethod("load", String::class.java, String::class.java).invoke(null, path, id)
            }
            val loaded = bridge.getMethod("library").invoke(null)
            if (id != loaded) {
                val version = KcNative::class.java.`package`?.implementationVersion
                throw UnsatisfiedLinkError(
                    "this JVM has loaded libkc ($loaded), and can't load another ($id" +
                        (if (version != null) ", kc-aa $version" else "") + "): restart the JVM (a Gradle daemon: ./gradlew --stop), " +
                        "or run each version of kc-aa in a process of its own",
                )
            }
            return bridge
        }
    }

    private fun running(): Class<*>? {
        var root = Thread.currentThread().threadGroup
        while (root.parent != null) {
            root = root.parent
        }
        var threads = arrayOfNulls<Thread>(root.activeCount() + 16)
        while (root.enumerate(threads) == threads.size) {
            threads = arrayOfNulls(threads.size * 2)
        }
        for (t in threads) {
            if (t != null && t.name == KcBridge.NAME) {
                return Class.forName(KcBridge.NAME, true, t.contextClassLoader)
            }
        }
        return null
    }

    /**
     * Defines [KcBridge] from this class loader's class file in a class loader that sees the
     * JDK's classes only and keeps nothing of this one. A class loader keeps the protection
     * domains of the classes that are calling when it is made, and with them their class
     * loaders, so [KcBridge.loader] makes it, as a class a [Definer] defines.
     */
    private fun define(): Class<*> {
        val file = KcBridge.NAME.replace('.', '/') + ".class"
        val bytes = (KcNative::class.java.getResourceAsStream("/$file") ?: throw IOException("no $file"))
            .use { it.readBytes() }
        val dir = Files.createTempDirectory("libkc")
        val cls = dir.resolve(file)
        try {
            Files.createDirectories(cls.parent)
            Files.write(cls, bytes)
            val urls = arrayOf(dir.toUri().toURL())
            // One argument, the array, as the method takes it.
            val loader = Definer().define(bytes).getMethod("loader", Array<URL>::class.java).invoke(null, urls)
            return Class.forName(KcBridge.NAME, true, loader as ClassLoader)
        } finally {
            var p: Path? = cls
            while (p != null && p.startsWith(dir)) {
                Files.deleteIfExists(p)
                p = p.parent
            }
        }
    }

    /** Defines [KcBridge] with a protection domain that names no class loader. */
    private class Definer : ClassLoader(null) {
        fun define(bytes: ByteArray): Class<*> =
            defineClass(KcBridge.NAME, bytes, 0, bytes.size, ProtectionDomain(null, null))
    }

    /**
     * Runs operation [op] on [request] and returns its response.
     *
     * @throws KcException if the operation fails
     * @throws KcPanicException if kc panicked, which is a bug in kc
     */
    @JvmStatic
    fun call(op: Int, request: ByteArray): ByteArray {
        val status = IntArray(1)
        val response = try {
            CALL.invokeExact(op, request, status) as ByteArray
        } catch (e: RuntimeException) {
            throw e
        } catch (e: Error) {
            throw e
        } catch (e: Throwable) {
            throw KcException(e.toString())
        }
        if (status[0] == KcBridge.OK) {
            return response
        }
        val message = String(response, Charsets.UTF_8)
        throw if (status[0] == KcBridge.PANIC) KcPanicException(message) else KcException(message)
    }

    /**
     * Has libkc run operation [op] on [request] once this class's loader is unreachable, unless
     * [cancelAtUnload] of [handle] comes first. It is how a handle that a class loader still
     * holds when it is dropped gets released.
     */
    @JvmStatic
    fun atUnload(handle: Long, op: Int, request: ByteArray) {
        AT_UNLOAD[handle] = AbstractMap.SimpleImmutableEntry(op, request)
    }

    /** Cancels [atUnload] of [handle]. */
    @JvmStatic
    fun cancelAtUnload(handle: Long) {
        AT_UNLOAD.remove(handle)
    }
}
