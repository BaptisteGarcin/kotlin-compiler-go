#!/bin/sh
# Times compiling kotlinx-coroutines-core (common, concurrent and jvm)
# with kc and kotlinc, and writes bench/results/time-coroutines.md.
#
#   bench/coroutines-time.sh                       # about 2 minutes
#   COOLDOWN=0 RUNS=3 WARM_RUNS=10 bench/coroutines-time.sh
#
# Both compilers get the build's options: the module name and
# -jvm-default=enable, and kotlinc also the others (explicit API mode,
# opt-ins, -progressive, no assertions, -jvm-target 1.8); kotlinc compiles
# the three source sets as fragments of a multiplatform module, as Gradle
# does. RUNS: cold kotlinc runs (kc always gets 10). WARM_RUNS: kotlinc
# runs in one JVM, of which the median of the second half is reported.
#
# Needs the same tools as bench/run.sh, the clone that bench/survey.sh
# makes, and for the first run network access to Maven Central, for the
# library's dependencies.
#
# Then it builds the same sources with Gradle (bench/gradle.py): with
# kotlinc in the warm Kotlin daemon, and with kc through
# tools/gradle/use-kc.init.gradle.kts, on kc -serve, at -j 1 and with a
# goroutine per CPU. GRADLE: the gradle command (default gradle).
# GRADLE_ROUNDS: rounds (default 12, at least 3). MAVEN_REPO: the Maven
# repository to resolve from (default Maven Central).
# COOLDOWN: seconds to idle before each run, outside the measured time (default 0).
set -eu
root=$(cd "$(dirname "$0")/.." && pwd)
: "${TMPDIR:=/tmp}"
tag=${TAG:-1.11.0}
clone="$TMPDIR/kc-survey/kotlinx-coroutines-$tag/kotlinx-coroutines-core"
deps="$TMPDIR/kc-coroutines-deps"
work="$TMPDIR/kc-coroutines-time"
results="$root/bench/results"
runs=${RUNS:-3}
cooldown=${COOLDOWN:-0}
warm_runs=${WARM_RUNS:-10}
kotlin_home=${KOTLIN_HOME:-/opt/homebrew/opt/kotlin/libexec}
stdlib="$kotlin_home/lib/kotlin-stdlib.jar"
cpus=$(getconf _NPROCESSORS_ONLN)
repo=${MAVEN_REPO:-https://repo1.maven.org/maven2/}
gradle=${GRADLE:-gradle}
gradle_rounds=${GRADLE_ROUNDS:-12}
export JAVA_OPTS="-Xmx${HEAP:-8g}"
export JAVA_HOME=${JAVA_HOME:-/opt/homebrew/opt/openjdk@21/libexec/openjdk.jdk/Contents/Home}
export PATH="$JAVA_HOME/bin:$PATH"

[ -d "$clone" ] || { echo "no kotlinx.coroutines clone at $clone: run bench/survey.sh first"; exit 1; }
command -v "$gradle" >/dev/null 2>&1 || { echo "no Gradle: install it, or set GRADLE to its command"; exit 1; }
[ "$gradle_rounds" -ge 3 ] || { echo "GRADLE_ROUNDS must be 3 or more: the first two are left out"; exit 1; }
mkdir -p "$deps"
cp=$stdlib
for jar in org/jetbrains/kotlinx/atomicfu-jvm/0.32.1/atomicfu-jvm-0.32.1.jar \
	com/google/android/annotations/4.1.1.4/annotations-4.1.1.4.jar \
	org/codehaus/mojo/animal-sniffer-annotations/1.24/animal-sniffer-annotations-1.24.jar; do
	f="$deps/$(basename "$jar")"
	[ -f "$f" ] || curl -fsSL -o "$f" "${repo%/}/$jar"
	cp="$cp:$f"
done
rm -rf "$work"
mkdir -p "$work/warm" "$results"
(cd "$root" && go build -o "$work/kc" ./cmd/kc)
javac -d "$work/warm" "$root/bench/warm/WarmKotlinc.java"

sets="common concurrent jvm"
# Both compilers build a copy of the source sets. kotlinx.coroutines 1.11.0
# marks one parameter @BuilderInference (common/src/channels/Deprecated.kt),
# which Kotlin 2.5 deprecates with an error; builder inference needs no
# annotation since K2, so the copy leaves it out. Nothing else is changed.
src="$work/src"
for s in $sets; do
	mkdir -p "$src/$s"
	cp -R "$clone/$s/src" "$src/$s/"
done
f="$src/common/src/channels/Deprecated.kt"
sed 's/@BuilderInference //' "$f" >"$f.new" && mv "$f.new" "$f"
dirs=$(for s in $sets; do echo "$src/$s/src"; done)
all=$(find $dirs -name '*.kt' | sort)
files=$(echo "$all" | wc -l | tr -d ' ')
lines=$(cat $all | wc -l | tr -d ' ')
fragments=$(for s in $sets; do find "$src/$s/src" -name '*.kt' | sort | sed "s|^|$s:|"; done | paste -sd, -)
module=kotlinx-coroutines-core
optins=$(for o in kotlin.ExperimentalMultiplatform kotlin.experimental.ExperimentalTypeInference kotlinx.coroutines.DelicateCoroutinesApi \
	kotlinx.coroutines.ExperimentalCoroutinesApi kotlinx.coroutines.ObsoleteCoroutinesApi kotlinx.coroutines.InternalCoroutinesApi \
	kotlinx.coroutines.FlowPreview; do printf ' -opt-in=%s' "$o"; done)
opts="-module-name $module -jvm-default=enable -Xmulti-platform$optins"
kotlinc_args="-nowarn -Xmulti-platform -Xexpect-actual-classes -Xfragments=common,concurrent,jvm
	-Xfragment-refines=concurrent:common,jvm:concurrent -Xfragment-sources=$fragments
	-progressive -Xexplicit-api=strict -Xdont-warn-on-error-suppression -Xno-param-assertions -Xno-call-assertions
	-Xno-receiver-assertions -jvm-target 1.8 -cp $cp $opts"

# shellcheck disable=SC2086 # the arguments are words
hyperfine --warmup 1 --runs 10 --style basic --export-json "$work/kc.json" \
	--prepare "rm -rf $work/out-kc && sleep $cooldown" \
	-n "kc -j 1" "$work/kc -j 1 -nowarn $opts -cp $cp -d $work/out-kc $(echo $dirs)" \
	-n "kc -j $cpus" "$work/kc -j $cpus -nowarn $opts -cp $cp -d $work/out-kc $(echo $dirs)"
# shellcheck disable=SC2086
hyperfine --runs "$runs" --style basic --export-json "$work/kotlinc.json" \
	--prepare "rm -rf $work/out-kotlinc && sleep $cooldown" \
	-n "kotlinc (cold JVM)" "kotlinc $(echo $kotlinc_args) -d $work/out-kotlinc $(echo $all)"
python3 -c 'import json, sys
r = [x for f in sys.argv[2:] for x in json.load(open(f))["results"]]
json.dump({"results": r}, open(sys.argv[1], "w"), indent=2)' \
	"$results/hyperfine-coroutines.json" "$work/kc.json" "$work/kotlinc.json"

# shellcheck disable=SC2086
warm=$(java $JAVA_OPTS -Dcooldown="$cooldown" -cp "$work/warm:$kotlin_home/lib/*" WarmKotlinc "$warm_runs" \
	$kotlinc_args -kotlin-home "$kotlin_home" -d "$work/out-warm" $all 2>/dev/null |
	tee "$results/warm-coroutines.txt" | tail -1)
echo "kotlinc (warm JVM): $warm"
# Gradle: the same library as a multiplatform build of its JVM target.
g="$work/gradle"
mkdir -p "$g"
cat > "$g/settings.gradle.kts" <<EOF
pluginManagement { repositories { maven("$repo"); gradlePluginPortal() } }
dependencyResolutionManagement { repositories { maven("$repo") } }
rootProject.name = "kotlinx-coroutines-core"
EOF
gradle_optins=$(for o in $optins; do printf '"%s", ' "${o#-opt-in=}"; done)
cat > "$g/build.gradle.kts" <<EOF
import org.jetbrains.kotlin.gradle.dsl.*
plugins { kotlin("multiplatform") version "2.5.0" }
kotlin {
    explicitApi()
    jvm {
        compilerOptions {
            jvmTarget.set(JvmTarget.JVM_1_8)
            moduleName.set("$module")
            jvmDefault.set(JvmDefaultMode.ENABLE)
            freeCompilerArgs.addAll("-Xno-param-assertions", "-Xno-call-assertions", "-Xno-receiver-assertions")
        }
    }
    compilerOptions {
        suppressWarnings.set(true)
        progressiveMode.set(true)
        optIn.addAll($gradle_optins)
        freeCompilerArgs.addAll("-Xexpect-actual-classes", "-Xdont-warn-on-error-suppression")
    }
    val common = sourceSets.getByName("commonMain")
    val concurrent = sourceSets.create("concurrentMain") { dependsOn(common) }
    val jvm = sourceSets.getByName("jvmMain")
    jvm.dependsOn(concurrent)
    common.kotlin.setSrcDirs(listOf("$src/common/src"))
    concurrent.kotlin.setSrcDirs(listOf("$src/concurrent/src"))
    jvm.kotlin.setSrcDirs(listOf("$src/jvm/src"))
    // Without the JPMS descriptor, which the commands above leave out too:
    // a Java source makes Gradle check the Java task's JVM target against Kotlin's.
    jvm.kotlin.exclude("module-info.java")
    sourceSets.getByName("commonTest").kotlin.setSrcDirs(listOf<String>())
    sourceSets.getByName("jvmTest").kotlin.setSrcDirs(listOf<String>())
    common.dependencies { implementation("org.jetbrains.kotlinx:atomicfu:0.32.1") }
    jvm.dependencies {
        compileOnly("com.google.android:annotations:4.1.1.4")
        compileOnly("org.codehaus.mojo:animal-sniffer-annotations:1.24")
    }
}
EOF
python3 "$root/bench/gradle.py" "$g" "$gradle_rounds" "$work/kc" :compileKotlinJvm > "$work/gradle.md"
classes_kc=$(find "$work/out-kc" -name '*.class' | wc -l | tr -d ' ')
classes_kotlinc=$(find "$work/out-kotlinc" -name '*.class' | wc -l | tr -d ' ')

{
	echo "# kc vs kotlinc on kotlinx-coroutines-core"
	echo
	echo "Kotlin/kotlinx.coroutines $tag's kotlinx-coroutines-core for the JVM: $files files, $lines lines (common, concurrent and jvm)."
	echo "Both compilers build a copy without the one \`@BuilderInference\` annotation (\`channels/Deprecated.kt\`) that Kotlin 2.5 rejects."
	echo
	echo "- Machine: $(uname -sm), $cpus CPUs"
	echo "- $(go version)"
	echo "- $(java -version 2>&1 | grep -v '^Picked up' | head -1)"
	echo "- $(kotlinc -version 2>&1 | grep -v '^Picked up' | tail -1)"
	echo "- kotlinc JVM options: $JAVA_OPTS"
	echo "- Cooldown before each run (outside timing): $cooldown s"
	echo "- kc frontend: ${KC_FRONTEND:-syntax}"
	echo
	python3 "$root/bench/summarize.py" "$results/hyperfine-coroutines.json" "kc -j 1" "kc -j $cpus" "kotlinc (cold JVM)"
	echo
	echo "- kotlinc in a warm JVM (median of the last $((warm_runs - warm_runs / 2)) of $warm_runs runs in one JVM): ${warm#warm median: }"
	echo "- Class files: kc $classes_kc, kotlinc $classes_kotlinc"
	echo
	cat "$work/gradle.md"
} >"$results/time-coroutines.md"
echo "wrote bench/results/time-coroutines.md"
