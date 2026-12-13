#!/usr/bin/env bash
# compile.sh compiles the JVM side of the JNI bridge (src) into CLASSES:
# KcBridge with javac, as it must name no class outside the JDK (it is
# defined in a class loader that sees the JDK only), and the rest with
# kotlinc. The Java files of each DIR (the tests) follow, against them.
#
#	jvm/libkc/compile.sh CLASSES [DIR...]
#
# It prints the Kotlin standard library's jar, which the classes need on
# their class path, in the form the host's java takes.
#
# The Kotlin compiler and its libraries are those of the Analysis API jar
# (jvm/aa-api): taken from jvm/ksp/build, where jvm/ksp/build.sh has
# downloaded them, or else downloaded from Maven Central (MAVEN_REPO) into
# jvm/libkc/build/m2. jvm/kc-aa/build.sh compiles src as part of kc-aa.jar
# with its own kotlinc, the same way.
set -euo pipefail
here=$(cd "$(dirname "$0")" && pwd)
dst=${1:?usage: compile.sh CLASSES [DIR...]}
shift
mkdir -p "$dst"
dst=$(cd "$dst" && pwd)
export JAVA_TOOL_OPTIONS=${KC_JAVA_TOOL_OPTIONS:-}

version=$(sed -n 's/^VERSION=//p' "$here/../aa-api/build.sh")
maven=${MAVEN_REPO:-https://repo1.maven.org/maven2}
jarpaths=(
	org/jetbrains/kotlin/kotlin-compiler/$version/kotlin-compiler-$version.jar
	org/jetbrains/kotlin/kotlin-stdlib/$version/kotlin-stdlib-$version.jar
	org/jetbrains/kotlin/kotlin-reflect/$version/kotlin-reflect-$version.jar
	org/jetbrains/kotlinx/kotlinx-coroutines-core-jvm/1.8.0/kotlinx-coroutines-core-jvm-1.8.0.jar
	org/jetbrains/annotations/23.0.0/annotations-23.0.0.jar
)
m2=$here/../ksp/build/aa/m2
for p in "${jarpaths[@]}"; do
	[ -s "$m2/$(basename "$p")" ] || { m2=$here/build/m2; break; }
done
mkdir -p "$m2"
# fetch downloads a jar into $m2, retrying on the 429s Maven Central sends
# to busy clients.
fetch() {
	local out=$m2/$(basename "$1")
	[ -s "$out" ] && return
	for i in 1 2 3 4 5 6 7 8; do
		curl -sSfL -o "$out.tmp" "$maven/$1" && mv "$out.tmp" "$out" && return
		sleep $((i * 3))
	done
	echo "compile.sh: can't download $maven/$1" >&2
	exit 1
}

# Paths and class paths as the host's java takes them: on Windows, in
# Git Bash, C:/... and ';'.
sep=: native=(echo)
if command -v cygpath >/dev/null; then
	sep=';' native=(cygpath -m)
fi
runtime=
for p in "${jarpaths[@]}"; do
	fetch "$p"
	runtime=$runtime${runtime:+$sep}$("${native[@]}" "$m2/$(basename "$p")")
done
stdlib=$("${native[@]}" "$m2/kotlin-stdlib-$version.jar")
classes=$("${native[@]}" "$dst")

src=$here/src/io/github/barteo/kc
javac --release 17 -d "$classes" "$("${native[@]}" "$src/KcBridge.java")"
# Diagnostics go to stderr: stdout is the class path.
java -Xmx1g -cp "$runtime" org.jetbrains.kotlin.cli.jvm.K2JVMCompiler -no-stdlib -no-reflect \
	-cp "$stdlib$sep$classes" -d "$classes" -module-name libkc -jvm-target 17 \
	$(find "$here/src" -name '*.kt' | while read -r f; do "${native[@]}" "$f"; done) >&2
for d in "$@"; do
	javac -cp "$classes$sep$stdlib" -d "$classes" $(find "$d" -name '*.java' | while read -r f; do "${native[@]}" "$f"; done)
done
echo "$stdlib"
