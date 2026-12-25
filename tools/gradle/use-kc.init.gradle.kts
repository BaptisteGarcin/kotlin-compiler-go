// Gradle init script that compiles Kotlin/JVM modules with kc in place of kotlinc.
//
//   KC=/path/to/kc ./gradlew assembleDebug --init-script tools/gradle/use-kc.init.gradle.kts
//
// Each KotlinCompile task (compileKotlin, compile<Variant>Kotlin, a multiplatform module's
// compileAndroidMain or compileKotlinJvm) first runs kc with the task's own
// sources, Java sources, class path, friend paths, module name and compiler plugins, writing into the
// task's output directory, and then skips kotlinc. Dexing, R8, packaging and javac consume kc's
// classes as they would kotlinc's.
//
// Environment:
//   KC         kc binary (default: kc on PATH)
//   KC_STRICT  1: a kc failure fails the build. Otherwise kotlinc compiles that module instead,
//              from scratch, and the build log says so.
//   KC_IGNORE_ARGS  comma-separated free compiler arguments, such as
//              -Xno-optimized-callable-references, that kc may leave out. Otherwise a module
//              with a free compiler argument that kc doesn't know, and that may change its class
//              files, is left to kotlinc with a warning that names it, or fails the build under
//              KC_STRICT=1.
//   KC_SKIP    comma-separated task paths to leave to kotlinc, such as :app:compileDebugKotlin
//   KC_ANY_KOTLIN  1: kc compiles a module whatever the project's Kotlin version. Otherwise a
//              module whose Kotlin Gradle plugin is of another minor version than the kotlinc kc
//              follows (kc -kotlin-version), such as 2.6.0 for kc's 2.5.0, is left to kotlinc,
//              with a warning, or fails the build under KC_STRICT=1, as kc would compile it by
//              that kotlinc's rules. Another patch or pre-release version, such as 2.5.0-RC2 or
//              2.5.20, only warns once: its class files may differ in small ways.
//   KC_VARIANTS  comma-separated Android build types or variants, such as debug or freeDebug, to
//              compile with kc, their unit and instrumented tests included. Every other variant
//              keeps kotlinc, and its compile task is left as it is, so it never reuses classes kc
//              wrote. A module without variants, such as a Kotlin/JVM library, serves all of
//              them: kc compiles it only in a build that runs tasks of listed variants and of no
//              other. A task whose variant the script cannot tell keeps kotlinc.
//   KC_KSP     directory of kc's KSP backend (jvm/kc-aa/build.sh writes it as
//              jvm/kc-aa/build/kc-ksp). With it, the KSP tasks (kspKotlin, ksp<Variant>Kotlin) of
//              the modules and variants kc compiles run KSP on kc: their KSP class path becomes
//              the directory's loader and KSP API jars and, from the task's own, KSP's
//              configuration classes, the Kotlin standard library and kotlinx.coroutines. The
//              processors see those jars only. Unless KC_STRICT=1, a task whose run on kc fails
//              runs stock KSP in its place, and the build log says so. When the processors'
//              own errors fail the run on kc, the log has them once: stock KSP's if it fails
//              too, and otherwise kc's, after a line that says stock KSP reported none. A
//              daemon's builds must name one directory with one libkc.so: after an upgrade of
//              kc, restart the daemon.
//              Checked with the KSP Gradle plugin 2.3.12 and 2.3.13.
//   KC_KSP_KEEP  0: KSP on kc loads the processors' classes anew for every task, as KSP's Gradle
//              plugin does. Otherwise it keeps them loaded between the tasks and builds of a
//              daemon, for as long as the processors' jars stay the same, so that a run doesn't
//              start on code the JVM has not compiled yet. A processor then keeps its static
//              state between runs.
//   KC_KSP_FORGET  1: KSP on kc keeps nothing of a module in memory for the daemon's next build.
//              Without it, the modules whose KSP tasks ran last keep their parsed files, models
//              and class paths, so that a build after an edit reads only what changed: gigabytes
//              in a large project, for a second or less of such a build.
//   KC_SERVE   0: each task runs kc as a process of its own. Otherwise the tasks compile on
//              kc -serve processes that the daemon keeps for its later tasks and builds, as it
//              keeps kotlinc warm: a server keeps what it read of a module's class path for the
//              module's next compile, and reads the build's own outputs on the class path (the
//              jars and directories under the root project's directory) anew each time. A task
//              goes to the server that compiled it last, if it is free, and a new server starts
//              when every one is busy, so there are as many as the build ran tasks at once. A
//              server that fails, and the servers of a kc binary that changed, are replaced;
//              a task whose server fails runs kc as a process of its own.
//   KC_SERVE_LIBRARIES  how many modules' class paths a server keeps, its kc -serve -libraries
//              (default 16)
//   KC_JOBS    kc's -j, how many goroutines check and generate code (default: one per CPU)
//   KC_JDK_HOME  JDK to compile against, in place of the task's Java toolchain
//   KC_IGNORE_PLUGINS  comma-separated compiler plugins, as artifact or group:artifact, that kc
//              may leave out because the program works without them (default:
//              compose-stability-compiler, which adds recomposition tracing and stability reports).
//              Kotlin's scripting plugin, which only compiles .kts scripts, is always left out.
//   KC_METRO_FACTORIES  1: modules that use Metro also get the factory classes and metadata that
//              Metro writes, kc's option generate-factories=true, so that the graphs of modules
//              that kotlinc compiles, such as those kc fails on, can use their declarations.
//
// kc applies the Compose, kotlinx.serialization, Parcelize, all-open (kotlin-spring), no-arg
// (kotlin-jpa) and Metro plugins, and passes kc the last three's options. A module that uses any other
// compiler plugin, such as one that generates code its program needs, is left to kotlinc, with a
// warning that names the plugin, or fails the build under KC_STRICT=1. kc compiles whole modules,
// so the tasks are not incremental. Included builds (build-logic) keep kotlinc. The script reads the tasks through reflection, as their types
// are not on an init script's class path, so it depends on the Kotlin Gradle plugin's getters
// (checked with 2.5.0-RC2, on a Kotlin/JVM module).
// The kc -serve processes of the daemon, for the compile tasks of its builds (see KC_SERVE). Each
// line a server reads is a compile's arguments, as a JSON array, and each it writes the answer:
// {"code": <exit code>, "out": "<what kc wrote>", "exit": <whether the server then exits>}.
object KcServe {
  class Server(val binary: String, val process: Process) {
    val input = process.outputStream.bufferedWriter(Charsets.UTF_8)
    val output = process.inputStream.bufferedReader(Charsets.UTF_8)
    val tasks = HashSet<String>()
  }
  private var binary: String? = null
  private val idle = ArrayList<Server>()

  // compile runs kc's args, the arguments after the binary, for a task on a server, and returns
  // kc's exit code and output, or null if no server answered.
  fun compile(kc: String, args: List<String>, task: String): Pair<Int, String>? {
    val server = take(kc, task) ?: return null
    try {
      server.input.write(args.joinToString(",", "[", "]") { quote(it) })
      server.input.write("\n")
      server.input.flush()
      val answer = server.output.readLine()
      if (answer == null) {
        server.process.destroy()
        return null
      }
      val code = Regex("\"code\":(-?\\d+)").find(answer)!!.groupValues[1].toInt()
      val (out, end) = unquote(answer, answer.indexOf("\"out\":\"") + 7)
      if ("\"exit\":true" in answer.substring(end)) server.input.close() else give(server, task)
      return code to out
    } catch (e: Exception) {
      server.process.destroy()
      return null
    }
  }

  // take returns a free server for the task, the one that compiled it last if it is free, starting
  // one if none is.
  @Synchronized private fun take(kc: String, task: String): Server? {
    val file = File(kc)
    val stamp = if (file.isFile) "${file.canonicalPath} ${file.length()} ${file.lastModified()}" else kc
    if (stamp != binary) {
      idle.forEach { runCatching { it.input.close() } }
      idle.clear()
      binary = stamp
    }
    idle.removeAll { !it.process.isAlive }
    val server = idle.lastOrNull { task in it.tasks } ?: idle.lastOrNull()
    if (server != null) {
      idle.remove(server)
      return server
    }
    return runCatching {
      val command = mutableListOf(kc, "-serve")
      System.getenv("KC_SERVE_LIBRARIES")?.let { command += listOf("-libraries", it) }
      val log = File(System.getProperty("java.io.tmpdir"), "kc-serve-${ProcessHandle.current().pid()}.log")
      Server(stamp, ProcessBuilder(command)
        .redirectError(ProcessBuilder.Redirect.appendTo(log)).start())
    }.getOrNull()
  }

  @Synchronized private fun give(server: Server, task: String) {
    if (server.binary != binary) {
      server.input.close()
      return
    }
    server.tasks += task
    idle += server
  }

  private fun quote(s: String): String {
    val b = StringBuilder("\"")
    for (c in s) {
      when {
        c == '"' -> b.append("\\\"")
        c == '\\' -> b.append("\\\\")
        c < ' ' -> b.append(String.format("\\u%04x", c.code))
        else -> b.append(c)
      }
    }
    return b.append('"').toString()
  }

  // unquote decodes the JSON string that starts at start, after its quote, and returns it and the
  // index after its closing quote.
  private fun unquote(s: String, start: Int): Pair<String, Int> {
    val b = StringBuilder()
    var i = start
    while (s[i] != '"') {
      if (s[i] != '\\') {
        b.append(s[i++])
        continue
      }
      when (val e = s[i + 1]) {
        'n' -> b.append('\n')
        't' -> b.append('\t')
        'r' -> b.append('\r')
        'b' -> b.append('\b')
        'f' -> b.append('\u000c')
        'u' -> b.append(s.substring(i + 2, i + 6).toInt(16).toChar())
        else -> b.append(e)
      }
      i += if (s[i + 1] == 'u') 6 else 2
    }
    return b.toString() to i + 1
  }
}

// The kotlinc version each kc binary follows, by kc -kotlin-version: null for a kc without it.
object KcKotlin {
  private val versions = HashMap<String, String?>()
  private val warned = HashSet<String>()

  @Synchronized fun of(kc: String): String? {
    val file = File(kc)
    val stamp = if (file.isFile) "${file.canonicalPath} ${file.length()} ${file.lastModified()}" else kc
    return versions.getOrPut(stamp) {
      runCatching {
        val process = ProcessBuilder(kc, "-kotlin-version").redirectErrorStream(true).start()
        val out = process.inputStream.bufferedReader().readText().trim()
        out.takeIf { process.waitFor() == 0 && Regex("\\d+\\.\\d+\\.\\d+\\S*").matches(it) }
      }.getOrNull()
    }
  }

  // once reports whether the daemon has not warned of key yet.
  @Synchronized fun once(key: String) = warned.add(key)
}

// kotlinc's arguments that a module's free compiler arguments may hold, by what kc does with
// them. Any other argument may change the class files in a way kc doesn't know: unknown.
object KcArgs {
  // The flags of language features that are off by default that kc takes too.
  val features = setOf(
    "-Xexplicit-context-arguments", "-Xcontext-sensitive-resolution", "-Xcollection-literals",
    "-Xcallable-references-to-contextual", "-Xcompanion-blocks", "-Xcompanion-blocks-and-extensions",
    "-Xlocal-type-aliases", "-Xconsistent-data-class-copy-visibility",
  )

  // Passed on to kc, below, under this name or another.
  private val forwarded = features + setOf(
    "-Xeager-lambda-analysis", "-Xfull-value-classes", "-Xname-based-destructuring",
    "-Xexplicit-api", "-XXexplicit-return-types", "-Xreturn-value-checker", "-Xescaping-functions",
    "-Xmulti-platform", "-Xexpect-actual-classes", "-Xjvm-expose-boxed", "-Xallow-kotlin-package",
    "-Xjsr305", "-Xjspecify-annotations", "-Xnullability-annotations", "-Xstring-concat",
    "-Xjdk-release", "-Xjvm-default", "-Xdebug", "-Xuse-fir-experimental-checkers",
    "-java-parameters", "-Werror", "-Wextra", "-nowarn", "-no-jdk",
    "-Xlambdas",
    "-Xsam-conversions",
    "-Xno-param-assertions", "-Xno-call-assertions", "-Xno-receiver-assertions", "-Xassertions",
  )

  // Those whose value may be the next argument.
  private val pairs = setOf("-opt-in", "-api-version", "-jvm-target", "-jvm-default", "-language-version", "-P")

  // These don't change the class files: they tell kotlinc how to run or what to report, or turn
  // on what Kotlin 2.5 does without them.
  private val harmless = setOf(
    "-verbose", "-no-stdlib", "-no-reflect",
    "-Xreport-perf", "-Xdetailed-perf", "-Xdump-perf", "-Xprofile", "-Xprofile-phases", "-Xlist-phases",
    "-Xverbose-phases", "-Xprint-configuration", "-Xreport-output-files", "-Xreport-all-warnings",
    "-Xrender-internal-diagnostic-names", "-Xbackend-threads", "-Xverify-ir", "-Xvalidate-bytecode",
    "-Xcheck-phase-conditions", "-Xuse-fast-jar-file-system", "-Xuse-old-class-files-reading",
    "-Xuse-fir-lt", "-Xuse-fir-ic", "-Xenable-incremental-compilation", "-Xallow-no-source-files",
    "-Xdisable-standard-script", "-Xdisable-default-scripting-plugin", "-Xno-reset-jar-timestamps",
    "-Xallow-pre-17-runtime-jdk", "-Xdont-warn-on-error-suppression", "-Xsuppress-version-warnings",
    "-Xsuppress-missing-builtins-error", "-Xskip-prerelease-check", "-Xskip-metadata-version-check",
    "-Xallow-unstable-dependencies",
    "-Xcontext-parameters", "-Xmulti-dollar-interpolation", "-Xnested-type-aliases",
    "-Xnon-local-break-continue", "-Xwhen-guards", "-Xannotation-target-all",
    "-Xannotation-default-target=param-property", "-Xexplicit-backing-fields",
    "-Xdata-flow-based-exhaustiveness", "-Xallow-reified-type-in-catch", "-Xallow-returns-result-of",
    "-Xallow-condition-implies-returns-contracts", "-Xallow-holdsin-contract",
    "-Xintrinsic-const-evaluation", "-Xlambdas=indy", "-Xsam-conversions=indy",
    // Where Compose's plugin writes its reports.
    "-P plugin:androidx.compose.compiler.plugins.kotlin:reportsDestination",
    "-P plugin:androidx.compose.compiler.plugins.kotlin:metricsDestination",
  )

  // kc does without these: a module is checked as Kotlin 2.5's default mode checks it, and its
  // warnings have their own levels.
  private val without = setOf(
    "-language-version", "-progressive", "-Xwarning-level",
  )

  // each returns the arguments, each joined by a space with its value if that is the next one.
  private fun each(args: List<String>): List<String> {
    val out = mutableListOf<String>()
    var i = 0
    while (i < args.size) {
      out += if (args[i] in pairs && i + 1 < args.size) "${args[i]} ${args[++i]}" else args[i]
      i++
    }
    return out
  }

  private fun String.isOneOf(names: Set<String>) =
    this in names || substringBefore('=') in names || substringBefore('=').substringBefore(' ') in names

  // unknown returns the arguments kc doesn't know.
  fun unknown(args: List<String>) = each(args).filterNot {
    it.startsWith("-XXLanguage:") || it.isOneOf(forwarded) || it.isOneOf(harmless) || it.isOneOf(without) ||
      it.isOneOf(pairs - "-P")
  }

  // leftOut returns the arguments whose modules kc compiles as if they weren't given.
  fun leftOut(args: List<String>) = each(args).filter { it.isOneOf(without) }

  // value returns the last value that args gives flag, as -flag=value or -flag value.
  fun value(args: List<String>, flag: String): String? =
    each(args).lastOrNull { it.startsWith("$flag=") || it.startsWith("$flag ") }?.substring(flag.length + 1)
}

if (gradle.parent == null) {
  // Kotlin/JVM compilations, Android's and a multiplatform module's JVM and Android targets'
  // included; not the multiplatform metadata (KotlinCompileCommon) or native ones.
  fun isKotlinCompile(task: Task) =
    task.javaClass.name.removeSuffix("_Decorated") == "org.jetbrains.kotlin.gradle.tasks.KotlinCompile"
  val useKc: Task.() -> Unit = {
    // A new kc binary recompiles the module.
    System.getenv("KC")?.let { kc ->
      inputs.file(kc).withPropertyName("kcBinary").withPathSensitivity(PathSensitivity.NONE)
    }
    // The class path entries under these are the build's own outputs, not its libraries.
    val buildRoot = project.rootDir.canonicalPath + File.separator
    val userHome = project.gradle.gradleUserHomeDir.canonicalPath + File.separator
    val build = System.identityHashCode(project.gradle)
    // The project's Kotlin version, its Kotlin Gradle plugin's.
    val projectKotlin = runCatching {
      Class.forName("org.jetbrains.kotlin.gradle.plugin.KotlinPluginWrapperKt", false, javaClass.classLoader)
        .getMethod("getKotlinPluginVersion", Project::class.java).invoke(null, project) as String
    }.getOrNull()
    doFirst {
      val task = this
      fun call(target: Any, name: String): Any? =
        target.javaClass.methods.first { it.name == name && it.parameterCount == 0 }.invoke(target)
      fun callPrefixed(target: Any, prefix: String): Any? =
        target.javaClass.methods.firstOrNull { it.name.startsWith(prefix) && it.parameterCount == 0 }
          ?.invoke(target)
      fun files(name: String) =
        (call(task, name) as org.gradle.api.file.FileCollection).asFileTree.files
      fun option(name: String) =
        (call(call(task, "getCompilerOptions")!!, name) as org.gradle.api.provider.Provider<*>).orNull

      if (task.path in System.getenv("KC_SKIP").orEmpty().split(',').map { it.trim() }) {
        return@doFirst
      }
      val kc = System.getenv("KC") ?: "kc"
      val strict = System.getenv("KC_STRICT") == "1"
      val kcKotlin = KcKotlin.of(kc)
      if (projectKotlin != null && kcKotlin != null && System.getenv("KC_ANY_KOTLIN") != "1") {
        fun minor(v: String) = v.split('.', '-').take(2)
        if (minor(projectKotlin) != minor(kcKotlin)) {
          val why = "${task.path} builds with Kotlin $projectKotlin, and kc follows kotlinc $kcKotlin"
          if (strict) throw GradleException("kc: $why (KC_ANY_KOTLIN=1 compiles it with kc)")
          logger.warn("kc: $why, so kotlinc compiles it")
          return@doFirst
        }
        if (projectKotlin != kcKotlin && KcKotlin.once("$build $projectKotlin")) {
          logger.warn("kc: the build is Kotlin $projectKotlin, and kc follows kotlinc $kcKotlin: their class files may differ in small ways")
        }
      }
      val dest = (call(task, "getDestinationDirectory") as org.gradle.api.file.DirectoryProperty).get().asFile
      val sources = (files("getSources") + files("getJavaSources"))
        .filter { it.name.endsWith(".kt") || it.name.endsWith(".java") }
        .map { it.path }.distinct().sorted()
      if (sources.none { it.endsWith(".kt") }) return@doFirst
      val libraries = (call(task, "getLibraries") as org.gradle.api.file.FileCollection).files
        .filter { it.exists() }.map { it.path }
      val friends = (call(task, "getFriendPaths") as org.gradle.api.file.FileCollection).files.map { it.path }
      // The plugins themselves, not their dependencies: the jars that register one.
      val registrars = listOf("CompilerPluginRegistrar", "ComponentRegistrar")
        .map { "META-INF/services/org.jetbrains.kotlin.compiler.plugin.$it" }
      val pluginJars = (call(task, "getPluginClasspath") as org.gradle.api.file.FileCollection).files
        .filter { f ->
          f.isFile && runCatching {
            java.util.zip.ZipFile(f).use { z -> registrars.any { z.getEntry(it) != null } }
          }.getOrDefault(false)
        }
      // group:artifact, for a jar in Gradle's cache (files-2.1/group/artifact/version/hash/jar).
      fun coordinates(jar: File): String {
        val parts = jar.path.split(File.separatorChar)
        val i = parts.indexOf("files-2.1")
        return if (i >= 0 && parts.size > i + 2) "${parts[i + 1]}:${parts[i + 2]}" else jar.nameWithoutExtension
      }
      val plugins = pluginJars.map { coordinates(it) }
      val known = mapOf(
        "compose-compiler-plugin" to "-compose",
        "serialization-compiler-plugin" to "-serialization",
        "parcelize-compiler" to "-parcelize",
        "dev.zacsweers.metro:compiler" to "-metro",
        // Turned on by their options, below.
        "allopen-compiler-plugin" to "",
        "noarg-compiler-plugin" to "",
        "sam-with-receiver-compiler-plugin" to "",
        "assignment-compiler-plugin" to "",
        "power-assert-compiler-plugin" to "",
        "lombok-compiler-plugin" to "-lombok",
      )
      val ignored = (System.getenv("KC_IGNORE_PLUGINS") ?: "compose-stability-compiler")
        .split(',').map { it.trim() }.filter { it.isNotEmpty() } + "kotlin-scripting-compiler-embeddable"
      val unsupported = pluginJars.map { coordinates(it) }.filter { c ->
        known.keys.none { c.contains(it) } && ignored.none { c == it || c.substringAfter(':') == it }
      }
      if (unsupported.isNotEmpty()) {
        val why = "${task.path} uses compiler plugins kc does not apply: ${unsupported.joinToString()}"
        if (strict) throw GradleException("kc: $why (KC_IGNORE_PLUGINS names plugins to leave out)")
        logger.warn("kc: $why, so kotlinc compiles it")
        return@doFirst
      }
      // The free compiler arguments, those of kotlinc's flags given a value, -Xdebug=true, as
      // the flags alone.
      val freeArgs = (option("getFreeCompilerArgs") as List<*>?).orEmpty().filterIsInstance<String>()
        .filterNot { it.endsWith("=false") }.map { it.removeSuffix("=true") }
      val ignoredArgs = System.getenv("KC_IGNORE_ARGS").orEmpty()
        .split(',').map { it.trim() }.filter { it.isNotEmpty() }
      val unknownArgs = KcArgs.unknown(freeArgs).filter { a -> ignoredArgs.none { a == it || a.substringBefore('=') == it } }
      if (unknownArgs.isNotEmpty()) {
        val why = "${task.path} uses compiler arguments kc does not know: ${unknownArgs.joinToString(" ")}"
        if (strict) throw GradleException("kc: $why (KC_IGNORE_ARGS names arguments to leave out)")
        logger.warn("kc: $why, so kotlinc compiles it")
        return@doFirst
      }
      // Options kc has no counterpart of, whose modules it compiles as if they weren't given.
      val language = option("getLanguageVersion")?.let { call(it, "getVersion") as String? }
      val leftOut = KcArgs.leftOut(freeArgs) +
        listOfNotNull(language?.takeIf { kcKotlin != null && !kcKotlin.startsWith("$it.") }?.let { "-language-version $it" }) +
        listOfNotNull("-progressive".takeIf { option("getProgressiveMode") == true })
      for (a in leftOut.distinct()) if (KcKotlin.once("$build $a")) {
        logger.warn("kc: ${task.path} is compiled with $a, which kc leaves out (this is said once a build)")
      }

      val args = mutableListOf(kc, "-d", dest.path)
      System.getenv("KC_JOBS")?.let { args += listOf("-j", it) }
      (option("getModuleName") as String?)?.let { args += listOf("-module-name", it) }
      // A module compiles against its class path and then the JDK of the task's Java toolchain,
      // as kotlinc does: an Android module's android.jar stands in for the JDK's classes, and
      // its unit tests still see the ones android.jar lacks, such as java.lang.management.
      val toolchainJdk = runCatching {
        val toolchain = call(task, "getKotlinJavaToolchain")!!
        val java = callPrefixed(toolchain, "getJavaExecutable") as org.gradle.api.file.RegularFileProperty
        java.get().asFile.canonicalFile.parentFile.parentFile.path
      }.getOrNull()
      when {
        option("getNoJdk") == true || "-no-jdk" in freeArgs -> args += "-no-jdk"
        System.getenv("KC_JDK_HOME") != null -> args += listOf("-jdk-home", System.getenv("KC_JDK_HOME"))
        toolchainJdk != null -> args += listOf("-jdk-home", toolchainJdk)
      }
      // kotlinc's default is enable: interface default methods plus DefaultImpls classes.
      val jvmDefault = option("getJvmDefault")?.let { call(it, "getCompilerArgument") as String }
        ?: KcArgs.value(freeArgs, "-jvm-default")
        ?: when (KcArgs.value(freeArgs, "-Xjvm-default")) { // its name before Kotlin 2.2
          "all" -> "no-compatibility"
          "disable" -> "disable"
          else -> "enable"
        }
      args += listOf("-jvm-default", jvmDefault)
      // Explicit API mode, as kotlinc's -Xexplicit-api: kotlin { explicitApi() } sets the task's
      // explicitApiMode (an internal property, whose getter's name is mangled), and a module's
      // free compiler arguments may give it, or -XXexplicit-return-types, too.
      val explicitApi = freeArgs.lastOrNull { it.startsWith("-Xexplicit-api=") }?.substringAfter('=')
        ?: runCatching {
          val mode = (callPrefixed(task, "getExplicitApiMode") as org.gradle.api.provider.Provider<*>?)?.orNull
          when (mode?.toString()?.lowercase()) {
            "strict" -> "strict"
            "warning" -> "warning"
            else -> null
          }
        }.getOrNull()
      if (explicitApi != null) args += "-Xexplicit-api=$explicitApi"
      freeArgs.lastOrNull { it.startsWith("-XXexplicit-return-types=") }?.let { args += it }
      // The return value checker, as kotlinc's -Xreturn-value-checker in the free arguments.
      freeArgs.lastOrNull { it.startsWith("-Xreturn-value-checker=") }?.let { args += it }
      // The requirement markers the whole module opts in to, as kotlinc's -opt-in: the module's
      // optIn option and -opt-in in its free arguments, each of which may list several.
      val freeOptIns = freeArgs.indices.mapNotNull { i ->
        when {
          freeArgs[i].startsWith("-opt-in=") -> freeArgs[i].substringAfter('=')
          freeArgs[i] == "-opt-in" -> freeArgs.getOrNull(i + 1)
          else -> null
        }
      }
      val optIns = (option("getOptIn") as List<*>?).orEmpty().filterIsInstance<String>() + freeOptIns
      for (marker in optIns.flatMap { it.split(',') }.map { it.trim() }.filter { it.isNotEmpty() }.distinct()) {
        args += listOf("-opt-in", marker)
      }
      // A multiplatform module's JVM compilation has expect and actual declarations, which are
      // errors without -Xmulti-platform, as with kotlinc: the task's multiPlatformEnabled (an
      // internal property, whose getter's name is mangled) says so, or its free arguments do.
      val multiPlatform = "-Xmulti-platform" in freeArgs || runCatching {
        (callPrefixed(task, "getMultiPlatformEnabled") as org.gradle.api.provider.Provider<*>?)?.orNull == true
      }.getOrDefault(false)
      if (multiPlatform) args += "-Xmulti-platform"
      // Every declaration that @JvmExposeBoxed could expose is, as kotlinc's -Xjvm-expose-boxed.
      if ("-Xjvm-expose-boxed" in freeArgs) args += "-Xjvm-expose-boxed"
      // Files in the kotlin package, which only the standard library may otherwise declare.
      if ("-Xallow-kotlin-package" in freeArgs) args += "-Xallow-kotlin-package"
      // The names of the methods' parameters for Java reflection: the module's javaParameters.
      if (option("getJavaParameters") == true || "-java-parameters" in freeArgs) args += "-java-parameters"
      // Warnings: the module's allWarningsAsErrors and extraWarnings, and the checks that its
      // free arguments ask for or leave out.
      if (option("getAllWarningsAsErrors") == true || "-Werror" in freeArgs) args += "-Werror"
      if (option("getExtraWarnings") == true || "-Wextra" in freeArgs) args += "-Wextra"
      for (flag in listOf("-Xexpect-actual-classes", "-Xuse-fir-experimental-checkers", "-Xdebug")) {
        if (flag in freeArgs) args += flag
      }
      // The null checks the module leaves out, and how its calls of assert compile (the last
      // -Xassertions counts), as with kotlinc.
      for (flag in listOf("-Xno-param-assertions", "-Xno-call-assertions", "-Xno-receiver-assertions")) {
        if (flag in freeArgs) args += flag
      }
      freeArgs.lastOrNull { it.startsWith("-Xassertions=") }?.let { args += it }
      freeArgs.filter { it.startsWith("-Xescaping-functions=") }.forEach { args += it }
      // The report levels of JSR-305's nicknames and defaults, as kotlinc's -Xjsr305, in order:
      // Spring's -Xjsr305=strict makes its @Nullable and @NonNullApi errors rather than warnings.
      freeArgs.filter { it.startsWith("-Xjsr305=") }.forEach { args += it }
      // The report level of jSpecify's annotations, as kotlinc's -Xjspecify-annotations: warn
      // or ignore for a module that isn't ready for their errors yet; the last one counts.
      freeArgs.filter { it.startsWith("-Xjspecify-annotations=") }.forEach { args += it }
      freeArgs.filter { it.startsWith("-Xnullability-annotations=") }.forEach { args += it }
      // How string templates are concatenated, as kotlinc's -Xstring-concat: the last one counts.
      freeArgs.filter { it.startsWith("-Xstring-concat=") }.forEach { args += it }
      // How lambdas compile, as kotlinc's -Xlambdas: indy or class; the last one counts.
      freeArgs.lastOrNull { it.startsWith("-Xlambdas=") }?.let { args += it }
      // How SAM conversions compile, as kotlinc's -Xsam-conversions: indy or class; the last one
      // counts.
      freeArgs.lastOrNull { it.startsWith("-Xsam-conversions=") }?.let { args += it }
      // The Java release whose API the JDK's classes are, as kotlinc's -Xjdk-release: the last
      // one counts.
      freeArgs.lastOrNull { it.startsWith("-Xjdk-release=") }?.let { args += it }
      // Language features, as kotlinc's -XXLanguage:+Name and the experimental features' own
      // flags, in order. kc fails a compile that turns on a feature it can't, and kotlinc then
      // compiles the module (see KC_STRICT).
      freeArgs.forEach {
        when {
          it.startsWith("-XXLanguage:") || it.startsWith("-Xname-based-destructuring=") || it in KcArgs.features -> args += it
          it == "-Xeager-lambda-analysis" ->
            args += listOf("-XXLanguage:+EagerLambdaAnalysis", "-XXLanguage:+InferThrowableTypeParameterToUpperBound")
          it == "-Xfull-value-classes" -> args += "-XXLanguage:+FullValueClasses"
        }
      }
      // The API version the module may use of the libraries, its apiVersion (a KotlinVersion,
      // whose getVersion is "2.2"), or an -api-version of its free arguments, which come later.
      (KcArgs.value(freeArgs, "-api-version") ?: option("getApiVersion")?.let { call(it, "getVersion") as String? })
        ?.let { args += listOf("-api-version", it) }
      // The JVM version the class files are for, the module's jvmTarget, as kotlinc's -jvm-target:
      // a library's inline functions built for a higher one are errors, as with kotlinc.
      (KcArgs.value(freeArgs, "-jvm-target") ?: option("getJvmTarget")?.let { call(it, "getTarget") as String })
        ?.let { args += listOf("-jvm-target", it) }
      if (option("getSuppressWarnings") == true || "-nowarn" in freeArgs) args += "-nowarn"
      if (libraries.isNotEmpty()) args += listOf("-cp", libraries.joinToString(File.pathSeparator))
      // The build's earlier modules' outputs, which a server reads anew for each compile.
      val outputs = libraries.filter { path ->
        File(path).canonicalPath.let { it.startsWith(buildRoot) && !it.startsWith(userHome) }
      }
      if (outputs.isNotEmpty()) args += listOf("-build-cp", outputs.joinToString(File.pathSeparator))
      if (friends.isNotEmpty()) args += listOf("-friend-paths", friends.joinToString(File.pathSeparator))
      for (jar in plugins) {
        val flag = known.entries.firstOrNull { jar.contains(it.key) }?.value
        if (!flag.isNullOrEmpty() && flag !in args) args += flag
      }
      val configs = (call(task, "getPluginOptions") as org.gradle.api.provider.Provider<*>).get() as List<*>
      // The all-open and no-arg plugins' (kotlin-spring's and kotlin-jpa's) presets and annotations,
      // those of the plugins of kotlin-dsl, power-assert's functions and
      // lombok's config, and the options of parcelize, serialization and Compose.
      val annotated = listOf("allopen", "noarg", "samWithReceiver", "assignment", "powerassert", "lombok")
      val others = listOf("org.jetbrains.kotlin.parcelize", "org.jetbrains.kotlinx.serialization", "androidx.compose.compiler.plugins.kotlin")
      for (id in annotated.map { "org.jetbrains.kotlin.$it" } + others) {
        for (config in configs) {
          for (option in ((call(config!!, "allOptions") as Map<*, *>)[id] as List<*>?).orEmpty()) {
            args += listOf("-P", "plugin:$id:${call(option!!, "getKey")}=${call(option, "getValue")}")
          }
        }
      }
      // Metro's options, as the Metro Gradle plugin passes them to kotlinc.
      if ("-metro" in args) {
        for (config in configs) {
          val all = call(config!!, "allOptions") as Map<*, *>
          for (option in (all["dev.zacsweers.metro.compiler"] as List<*>?).orEmpty()) {
            args += listOf("-P", "plugin:dev.zacsweers.metro.compiler:${call(option!!, "getKey")}=${call(option, "getValue")}")
          }
        }
        if (System.getenv("KC_METRO_FACTORIES") == "1") {
          args += listOf("-P", "plugin:dev.zacsweers.metro.compiler:generate-factories=true")
        }
      }
      val left = plugins.filter { jar -> known.keys.none { jar.contains(it) } }
      if (left.isNotEmpty()) logger.info("kc: ${task.path} leaves out compiler plugins $left")
      logger.info("kc: ${task.path}: ${args.joinToString(" ")} <${sources.size} files>")
      args += sources

      dest.deleteRecursively()
      dest.mkdirs()
      val started = System.nanoTime()
      val served = if (System.getenv("KC_SERVE") == "0") null else KcServe.compile(kc, args.drop(1), task.path)
      val (exit, output) = served ?: run {
        val process = ProcessBuilder(args).redirectErrorStream(true).start()
        val output = process.inputStream.bufferedReader().readText()
        process.waitFor() to output
      }
      val ms = (System.nanoTime() - started) / 1_000_000
      if (exit == 0) {
        if (output.isNotBlank()) logger.info(output)
        // KGP's incremental caches describe kotlinc's last output, not kc's.
        for (prefix in listOf("getTaskBuildCacheableOutputDirectory", "getTaskBuildLocalStateDirectory")) {
          (callPrefixed(task, prefix) as? org.gradle.api.file.DirectoryProperty)?.orNull?.asFile?.deleteRecursively()
        }
        logger.lifecycle("kc: ${task.path}: ${sources.size} files in $ms ms${if (served != null) " (kc -serve)" else ""}")
        throw StopExecutionException()
      }
      // The errors, which follow the warnings of the files before them, or with -Werror the
      // warnings.
      val lines = output.lines().filter { it.isNotBlank() }
      val excerpt = lines.filterNot { ": warning: " in it || it.endsWith("-Werror specified") }
        .ifEmpty { lines }.take(20).joinToString("\n")
      if (strict) throw GradleException("kc failed on ${task.path}:\n$excerpt")
      logger.warn("kc failed on ${task.path}, so kotlinc compiles it:\n$excerpt")
      dest.deleteRecursively()
      task.javaClass.getMethod("setIncremental", Boolean::class.javaPrimitiveType).invoke(task, false)
    }
  }
  fun isKsp(task: Task) =
    task.javaClass.name.removeSuffix("_Decorated") == "com.google.devtools.ksp.gradle.KspAATask"
  val useKcKsp: Task.() -> Unit = {
    val home = System.getenv("KC_KSP")
    if (home != null && path !in System.getenv("KC_SKIP").orEmpty().split(',').map { it.trim() }) {
      val classpath = javaClass.getMethod("getKspClasspath").invoke(this) as ConfigurableFileCollection
      val stock = project.files(classpath.from.toList())
      // The directory's API is the one its KSP is compiled against. The configuration classes
      // stay the plugin's version, as the plugin passes KSP a serialized configuration.
      classpath.setFrom(
        File(home, "kc-ksp-loader.jar"),
        File(home, "symbol-processing-api.jar"),
        stock.filter { f -> listOf("api", "aa-embeddable").none { f.name.startsWith("symbol-processing-$it-") } },
      )
      inputs.file(File(home, "libkc.so")).withPropertyName("kcKspLibrary").withPathSensitivity(PathSensitivity.NONE)
      inputs.dir(File(home, "lib")).withPropertyName("kcKspBackend").withPathSensitivity(PathSensitivity.RELATIVE)
      doFirst {
        // The loader reads the property, named by its own class path, when its run fails.
        val key = "kc.ksp.stock:" + classpath.files.joinToString(File.pathSeparator) { it.path }
        if (System.getenv("KC_STRICT") == "1") {
          System.clearProperty(key)
        } else {
          System.setProperty(key, stock.files.joinToString(File.pathSeparator) { it.path })
        }
      }
    }
  }
  val listed = System.getenv("KC_VARIANTS")?.split(',')?.map { it.trim() }
  if (listed == null) {
    allprojects { tasks.matching { isKotlinCompile(it) }.configureEach { useKc(this) } }
    // Once the plugin has set the tasks' class paths.
    gradle.taskGraph.whenReady {
      for (task in allTasks) if (isKsp(task) && task.project.gradle == gradle) useKcKsp(task)
    }
  } else {
    fun call(target: Any, name: String): Any? =
      target.javaClass.methods.first { it.name == name && it.parameterCount == 0 }.invoke(target)
    // The components of each project that has an Android plugin: a variant and its test
    // components by name, each with the variant's name and build type.
    val components = mutableMapOf<Project, MutableMap<String, Pair<String, String?>>>()
    allprojects {
      val known = mutableMapOf<String, Pair<String, String?>>()
      val project = this
      pluginManager.withPlugin("com.android.base") { components[project] = known }
      val plugins = listOf("application", "library", "dynamic-feature", "test").map { "com.android.$it" }
      for (plugin in plugins) pluginManager.withPlugin(plugin) {
        runCatching {
          val extension = extensions.getByName("androidComponents")
          extension.javaClass.methods
            .first { it.name == "onVariants" && it.parameterTypes.lastOrNull() == Action::class.java }
            .invoke(extension, call(call(extension, "selector")!!, "all"), Action<Any> {
              runCatching {
                val variant = (call(this, "getName") as String) to (call(this, "getBuildType") as String?)
                for (component in call(this, "getComponents") as List<*>) {
                  known[call(component!!, "getName") as String] = variant
                }
              }
            })
        }
      }
    }
    // Tasks get kc once the build knows which ones it runs: a task that keeps kotlinc is left as
    // it is, so it stays up to date after a kotlinc build and reruns after a kc one.
    gradle.taskGraph.whenReady {
      fun isListed(variant: Pair<String, String?>) = variant.first in listed || variant.second in listed
      val running = allTasks.flatMap { task ->
        components[task.project].orEmpty().values.distinct()
          .filter { task.name.contains(it.first.replaceFirstChar { c -> c.uppercase() }) }
      }
      val onlyListed = running.isNotEmpty() && running.all { isListed(it) }
      for (task in allTasks) {
        val compile = isKotlinCompile(task)
        if (!compile && !isKsp(task) || task.project.gradle != gradle) continue
        val prefix = if (compile) "compile" else "ksp"
        val known = components[task.project]
        val variant = known?.entries?.firstOrNull {
          val name = it.key.replaceFirstChar { c -> c.uppercase() }
          task.name == "$prefix${name}Kotlin" || task.name == "$prefix${name}KotlinAndroid"
        }?.value
        // A module without variants serves every variant, so kc compiles it only in a build of
        // listed variants alone.
        if (if (known == null) onlyListed else variant != null && isListed(variant)) {
          if (compile) useKc(task) else useKcKsp(task)
        } else {
          task.logger.info("kc: KC_VARIANTS leaves ${task.path} to ${if (compile) "kotlinc" else "stock KSP"}")
        }
      }
    }
  }
}
