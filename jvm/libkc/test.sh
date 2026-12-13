#!/usr/bin/env bash
# test.sh builds libkc.so and runs the JNI bridge's stress test (Stress.java)
# and its test in several class loaders (Loaders.java) twice: plainly, and
# with the JDK's libjsig preloaded for signal chaining, which is how a
# Gradle daemon hosting the library should run.
#
#	jvm/libkc/test.sh [threads [callsPerThread]]
#	jvm/libkc/test.sh gradle [threads [callsPerThread]]
#
# With "gradle" it runs the test inside a Gradle daemon instead (gradle/),
# a fresh daemon for each of the two runs: three builds in it, each running
# the test as the KSP plugin runs KSP (gradle/build.gradle.kts). The first
# loads the library; the second reuses the class loader kept by class path;
# the third has another class path, so a new class loader, which shares
# the library the first one loaded. GRADLE is the gradle command (default
# gradle).
#
# Both also run Loaders with the library found on the class path, in a
# natives jar (natives.sh), as the Maven artifacts deliver it, with no
# kc.lib: it is copied to a cache directory once, and a second run loads
# the same copy without writing it again.
set -euo pipefail
here=$(cd "$(dirname "$0")" && pwd)
root=$(cd "$here/../.." && pwd)
out=$here/build
mkdir -p "$out/classes"
java_home=${JAVA_HOME:-$(dirname "$(dirname "$(readlink -f "$(command -v javac)")")")}
export JAVA_TOOL_OPTIONS=${KC_JAVA_TOOL_OPTIONS:-}

"$here/build.sh" "$out" >/dev/null
stdlib=$("$here/compile.sh" "$out/classes" "$here/test")
# The classes and the Kotlin standard library, which each class loader of
# the tests has a copy of.
classpath=$out/classes:$stdlib

if [ "${1:-}" = gradle ]; then
	shift
	g() { ${GRADLE:-gradle} -q --daemon -p "$here/gradle" --project-cache-dir "$out/gradle" stress \
		-Pclasses="$classpath" -Plib="$out/libkc.so" -Pargs="$stress_args" "$@"; }
	daemon() {
		${GRADLE:-gradle} -q --stop -p "$here/gradle" >/dev/null
		echo "-- build 1"; g
		echo "-- build 2, same daemon"; g
		echo "-- build 3, a new class loader"
		mkdir -p "$out/extra"
		g -Pextra="$out/extra"
		${GRADLE:-gradle} -q --stop -p "$here/gradle" >/dev/null
	}
	stress_args="$*"
	echo "== gradle daemon"
	daemon
	echo "== gradle daemon with libjsig"
	LD_PRELOAD=$java_home/lib/libjsig.so daemon
	exit 0
fi
stress() {
	java -Xss512k -Dkc.lib="$out/libkc.so" -cp "$classpath" Stress "$@"
	java -Dkc.lib="$out/libkc.so" -cp "$classpath" Loaders "$classpath"
}
echo "== plain"
stress "$@"
echo "== with libjsig"
LD_PRELOAD=$java_home/lib/libjsig.so stress "$@"

# The library from a natives jar on the class path, and another natives
# jar, whose library differs by a byte, which the JVM must refuse.
echo "== from the class path"
"$here/natives.sh" "$out/libkc.so" "$out/natives.jar" >/dev/null
mkdir -p "$out/other"
cp "$out/libkc.so" "$out/other/libkc.so"
printf '\0' >> "$out/other/libkc.so"
"$here/natives.sh" "$out/other/libkc.so" "$out/other-natives.jar" >/dev/null
cache=$out/cache
rm -rf "$cache"
fromjar() {
	java -Dkc.cache.dir="$cache" -cp "$classpath" Loaders "$classpath:$out/natives.jar" "$classpath:$out/other-natives.jar"
}
fromjar
copy=$cache/libkc/$(sha256sum "$out/libkc.so" | cut -d' ' -f1)/libkc.so
[ -f "$copy" ] || { echo "FAIL: no $copy"; exit 1; }
before=$(stat -c %Y.%i "$copy")
sleep 1
fromjar
[ "$(stat -c %Y.%i "$copy")" = "$before" ] || { echo "FAIL: the second run wrote the cached library again"; exit 1; }
echo "the cached library: loaded again as it was"
# A relative kc.cache.dir names the same copy: System.load takes only an
# absolute path.
(cd "$out" && cache=cache fromjar)
[ "$(stat -c %Y.%i "$copy")" = "$before" ] || { echo "FAIL: a relative kc.cache.dir wrote the cached library again"; exit 1; }
echo "a relative kc.cache.dir: the same copy"
