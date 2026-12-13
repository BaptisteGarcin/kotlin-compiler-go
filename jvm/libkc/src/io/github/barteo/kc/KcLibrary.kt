package io.github.barteo.kc

import java.io.File
import java.io.IOException
import java.net.URL
import java.nio.file.AtomicMoveNotSupportedException
import java.nio.file.FileAlreadyExistsException
import java.nio.file.Files
import java.nio.file.Path
import java.nio.file.StandardCopyOption
import java.security.MessageDigest
import java.util.HexFormat
import java.util.Locale

/**
 * Finds libkc on the class path: the jar of the Maven artifact
 * `io.github.barteo.kc:libkc:<version>:natives-<os>-<arch>` holds it as the resource
 * [resource], with its SHA-256 in hex next to it (`.sha256`). A JVM can't load a library out of
 * a jar, so it is copied to `<cache>/libkc/<sha256>/<name>` once and loaded from there: the
 * cache directory is the system property `kc.cache.dir`, or else the user's cache directory's
 * `kc`. A copy is written to a temporary file and moved into place, and one that is there is
 * never written again, since a JVM may have it loaded (on Windows, it is locked), so JVMs and
 * class loaders that load the same library load the same file.
 */
internal object KcLibrary {
    /** The library's file and its SHA-256 in hex. */
    data class Found(val path: Path, val sha256: String)

    /** The host's platform as the natives classifiers name it, such as `linux-x86_64`. */
    fun platform(): String {
        val osName = System.getProperty("os.name", "").lowercase(Locale.ROOT)
        val os = when {
            osName.startsWith("linux") -> "linux"
            osName.startsWith("mac") || osName.startsWith("darwin") -> "macos"
            osName.startsWith("windows") -> "windows"
            else -> osName
        }
        val arch = when (val a = System.getProperty("os.arch", "").lowercase(Locale.ROOT)) {
            "amd64", "x86_64", "x64" -> "x86_64"
            "aarch64", "arm64" -> "aarch64"
            else -> a
        }
        return "$os-$arch"
    }

    /** The library's resource name, such as `io/github/barteo/kc/natives/linux-x86_64/libkc.so`. */
    fun resource(): String = "io/github/barteo/kc/natives/" + platform() + "/" + System.mapLibraryName("kc")

    /**
     * Returns the library [loader] has for this platform, copied to the cache, or null if it
     * has none.
     */
    fun find(loader: ClassLoader?): Found? {
        val name = resource()
        val lib = resourceOf(loader, name) ?: return null
        val sum = resourceOf(loader, "$name.sha256")
        var sha256: String? = null
        if (sum != null) {
            val text = sum.openStream().use { String(it.readBytes(), Charsets.US_ASCII) }
            sha256 = text.trim().split(Regex("\\s+"))[0].lowercase(Locale.ROOT)
            if (!sha256.matches(Regex("[0-9a-f]{64}"))) {
                throw IOException("$sum isn't a SHA-256")
            }
        }
        val root = cacheDir().resolve("libkc")
        val file = System.mapLibraryName("kc")
        if (sha256 != null) {
            val target = root.resolve(sha256).resolve(file)
            if (Files.isRegularFile(target)) {
                return Found(target, sha256)
            }
        }
        // Copy it, computing its hash, next to where it goes, and move it into place.
        Files.createDirectories(root)
        val tmp = Files.createTempFile(root, "libkc", ".tmp")
        try {
            val md = MessageDigest.getInstance("SHA-256")
            lib.openStream().use { input ->
                Files.newOutputStream(tmp).use { out ->
                    val buf = ByteArray(1 shl 16)
                    while (true) {
                        val n = input.read(buf)
                        if (n <= 0) break
                        md.update(buf, 0, n)
                        out.write(buf, 0, n)
                    }
                }
            }
            val got = HexFormat.of().formatHex(md.digest())
            if (sha256 != null && sha256 != got) {
                throw IOException("$lib has SHA-256 $got, but $sum says $sha256")
            }
            val target = root.resolve(got).resolve(file)
            if (!Files.isRegularFile(target)) {
                Files.createDirectories(target.parent)
                tmp.toFile().setExecutable(true, false)
                try {
                    Files.move(tmp, target, StandardCopyOption.ATOMIC_MOVE)
                } catch (e: AtomicMoveNotSupportedException) {
                    try {
                        Files.move(tmp, target)
                    } catch (ignored: FileAlreadyExistsException) {
                        // Another JVM or class loader put it there first.
                    }
                } catch (ignored: FileAlreadyExistsException) {
                    // Another JVM or class loader put it there first.
                }
            }
            return Found(target, got)
        } finally {
            Files.deleteIfExists(tmp)
        }
    }

    private fun resourceOf(loader: ClassLoader?, name: String): URL? =
        if (loader == null) ClassLoader.getSystemResource(name) else loader.getResource(name)

    /**
     * `kc.cache.dir`, or else the user's cache directory's `kc`, as an absolute path:
     * [System.load] takes no other, and `kc.cache.dir` may be relative.
     */
    fun cacheDir(): Path {
        val dir = System.getProperty("kc.cache.dir")
        if (!dir.isNullOrEmpty()) {
            return Path.of(dir).toAbsolutePath()
        }
        val home = System.getProperty("user.home", ".")
        val os = System.getProperty("os.name", "").lowercase(Locale.ROOT)
        val base = when {
            os.startsWith("windows") -> System.getenv("LOCALAPPDATA").takeUnless { it.isNullOrEmpty() }
                ?: (home + File.separator + "AppData" + File.separator + "Local")
            os.startsWith("mac") -> "$home/Library/Caches"
            else -> System.getenv("XDG_CACHE_HOME").takeUnless { it.isNullOrEmpty() } ?: "$home/.cache"
        }
        return Path.of(base, "kc").toAbsolutePath()
    }
}
