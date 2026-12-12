#!/bin/sh
# Benchmarks kc against kotlinc on generated projects.
#
#   bench/run.sh                                        # quick: 200 files, about 1 minute
#   SIZES=500 RUNS=1 WARM_RUNS=4 bench/run.sh           # thorough: about 9 minutes
#
# SIZES: project sizes in files. RUNS: cold kotlinc runs per size (kc
# always gets 5). WARM_RUNS: kotlinc runs in one JVM; the median of the
# second half is reported. HEAP: kotlinc's maximum heap (default 8g).
#
# Needs: go, java (JDK 21), kotlinc, hyperfine, Gradle. Results go to bench/results/.
# COOLDOWN: seconds to idle before each run, outside the measured time (default 0).
#
# Then it builds each project with Gradle (bench/gradle.py): with kotlinc
# in the warm Kotlin daemon, and with kc through
# tools/gradle/use-kc.init.gradle.kts, on kc -serve, at -j 1 and with a
# goroutine per CPU. GRADLE: the gradle command (default gradle).
# GRADLE_ROUNDS: rounds (default 5, at least 3). MAVEN_REPO: the Maven
# repository to resolve from (default Maven Central).
set -eu
root=$(cd "$(dirname "$0")/.." && pwd)
: "${TMPDIR:=/tmp}"
work="$TMPDIR/kc-bench"
results="$root/bench/results"
sizes=${SIZES:-200}
runs=${RUNS:-2}
cooldown=${COOLDOWN:-0}
warm_runs=${WARM_RUNS:-5}
kotlin_home=${KOTLIN_HOME:-/opt/homebrew/opt/kotlin/libexec}
# kotlinc always reads the Kotlin standard library; give kc the same jar.
stdlib="$kotlin_home/lib/kotlin-stdlib.jar"
cpus=$(getconf _NPROCESSORS_ONLN)
repo=${MAVEN_REPO:-https://repo1.maven.org/maven2/}
gradle=${GRADLE:-gradle}
gradle_rounds=${GRADLE_ROUNDS:-5}
command -v "$gradle" >/dev/null 2>&1 || { echo "no Gradle: install it, or set GRADLE to its command"; exit 1; }
[ "$gradle_rounds" -ge 3 ] || { echo "GRADLE_ROUNDS must be 3 or more: the first two are left out"; exit 1; }
# kotlinc's launcher defaults to -Xmx512M, too small for the larger projects.
# HEAP: kotlinc's maximum heap; at 1,000 files, 4g leaves it mostly
# collecting garbage.
export JAVA_OPTS="-Xmx${HEAP:-8g}"
# Homebrew's kotlinc otherwise picks the newest JDK; use the same one everywhere.
export JAVA_HOME=${JAVA_HOME:-/opt/homebrew/opt/openjdk@21/libexec/openjdk.jdk/Contents/Home}
export PATH="$JAVA_HOME/bin:$PATH"

mkdir -p "$work" "$results"
(cd "$root" && go build -o "$work/kc" ./cmd/kc && go build -o "$work/gen" ./bench/gen)
mkdir -p "$work/warm"
javac -d "$work/warm" "$root/bench/warm/WarmKotlinc.java"

summary="$results/summary-$(echo $sizes | tr ' ' '-').md"
{
	echo "# kc vs kotlinc"
	echo
	echo "- Machine: $(uname -sm), $cpus CPUs"
	echo "- $(go version)"
	echo "- $(java -version 2>&1 | grep -v '^Picked up' | head -1)"
	echo "- $(kotlinc -version 2>&1 | grep -v '^Picked up' | tail -1)"
	echo "- kotlinc JVM options: $JAVA_OPTS"
	echo "- Cooldown before each run (outside timing): $cooldown s"
	echo "- kc frontend: ${KC_FRONTEND:-syntax}"
	echo
} >"$summary"

for n in $sizes; do
	src="$work/src$n"
	rm -rf "$src"
	"$work/gen" -n "$n" -o "$src"
	lines=$(cat "$src"/*.kt | wc -l | tr -d ' ')
	echo "== $n files, $lines lines"

	# kc takes at most a few seconds and varies little, so 5 runs are enough.
	hyperfine --warmup 1 --runs 5 --style basic \
		--export-json "$work/kc-$n.json" \
		--prepare "rm -rf $work/out-kc && sleep $cooldown" \
		-n "kc -j 1" "$work/kc -j 1 -nowarn -cp $stdlib -d $work/out-kc $src" \
		-n "kc -j $cpus" "$work/kc -j $cpus -nowarn -cp $stdlib -d $work/out-kc $src"
	hyperfine --runs "$runs" --style basic \
		--export-json "$work/kotlinc-$n.json" \
		--prepare "rm -rf $work/out-kotlinc && sleep $cooldown" \
		-n "kotlinc (cold JVM)" "kotlinc -nowarn -d $work/out-kotlinc $src"
	python3 -c 'import json, sys
r = [x for f in sys.argv[2:] for x in json.load(open(f))["results"]]
json.dump({"results": r}, open(sys.argv[1], "w"), indent=2)' \
		"$results/hyperfine-$n.json" "$work/kc-$n.json" "$work/kotlinc-$n.json"

	iters=$warm_runs
	warm=$(java $JAVA_OPTS -Dcooldown="$cooldown" -cp "$work/warm:$kotlin_home/lib/*" WarmKotlinc "$iters" \
		-nowarn -kotlin-home "$kotlin_home" -d "$work/out-warm" "$src" 2>/dev/null | tee "$results/warm-$n.txt" | tail -1)
	echo "kotlinc (warm JVM): $warm"

	# Both compilers' output must print the same checksum.
	sum_kc=$(java -cp "$work/out-kc:$stdlib" MainKt 2>/dev/null)
	sum_kotlinc=$(kotlin -cp "$work/out-kotlinc" MainKt 2>/dev/null)
	same=yes
	[ "$sum_kc" = "$sum_kotlinc" ] || same="NO ($sum_kc vs $sum_kotlinc)"

	# Gradle: the same project as a Kotlin/JVM module.
	g="$work/gradle$n"
	rm -rf "$g"
	mkdir -p "$g"
	cat > "$g/settings.gradle.kts" <<EOF
pluginManagement { repositories { maven("$repo"); gradlePluginPortal() } }
dependencyResolutionManagement { repositories { maven("$repo") } }
rootProject.name = "gen$n"
EOF
	cat > "$g/build.gradle.kts" <<EOF
plugins { kotlin("jvm") version "2.5.0" }
kotlin {
    compilerOptions { suppressWarnings.set(true) }
    sourceSets.getByName("main").kotlin.setSrcDirs(listOf("$src"))
    sourceSets.getByName("test").kotlin.setSrcDirs(listOf<String>())
}
EOF
	python3 "$root/bench/gradle.py" "$g" "$gradle_rounds" "$work/kc" :compileKotlin > "$work/gradle$n.md"

	{
		echo "## $n files ($lines lines)"
		echo
		python3 "$root/bench/summarize.py" "$results/hyperfine-$n.json" "kc -j 1" "kc -j $cpus" "kotlinc (cold JVM)"
		echo
		echo "- kotlinc in a warm JVM (median of the last $((iters - iters / 2)) of $iters runs in one JVM): ${warm#warm median: }"
		echo "- Same program output: $same ($sum_kc)"
		echo
		sed 's/^## /### /' "$work/gradle$n.md"
		echo
	} >>"$summary"
done
echo "wrote $summary"
