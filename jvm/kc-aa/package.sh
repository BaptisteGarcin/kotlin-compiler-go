#!/usr/bin/env bash
# package.sh lays out the files of kc's Maven artifacts for jvm/publish,
# which publishes them (docs/analysis-api.md, "Published artifacts"):
#
#	io.github.barteo.kc:kc-aa        build/kc-aa.jar (build.sh) and its sources
#	io.github.barteo.kc:kc-aa-api    the Analysis API jar jvm/aa-api builds, and its sources
#	io.github.barteo.kc:libkc        a natives jar per platform (jvm/libkc/natives.sh)
#
#	jvm/kc-aa/package.sh [OUT_DIR]
#
# It runs build.sh, then writes OUT_DIR (default build/publish): kc-aa.jar,
# kc-aa-sources.jar, kc-aa-api.jar, kc-aa-api-sources.jar, NOTICE-kc-aa-api
# and natives/libkc-natives-<platform>.jar for the host. Natives jars of
# other platforms, as the release workflow builds them on their own
# runners, go in OUT_DIR/natives too: KC_NATIVES=DIR copies those in DIR.
# KC_VERSION is the version (default <kotlin>-SNAPSHOT); it goes into
# kc-aa.jar's manifest, and OUT_DIR/version.txt has it for jvm/publish.
set -euo pipefail

here=$(cd "$(dirname "$0")" && pwd)
root=$(cd "$here/../.." && pwd)
dst=${1:-$here/build/publish}
export KC_VERSION=${KC_VERSION:-$(sed -n 's/^  KOTLIN_VERSION: *//p' "$root/.github/workflows/pr-checks.yml")-SNAPSHOT}
export SOURCE_DATE_EPOCH=${SOURCE_DATE_EPOCH:-$(git -C "$root" log -1 --format=%ct)}

"$here/build.sh" >/dev/null
aa=$here/../ksp/build/aa
out=$here/build

rm -rf "$dst"
mkdir -p "$dst/natives"
dst=$(cd "$dst" && pwd)
echo "$KC_VERSION" > "$dst/version.txt"

# jar --date is JDK 19 and later.
date=$(date -u -d "@$SOURCE_DATE_EPOCH" +%Y-%m-%dT%H:%M:%SZ 2>/dev/null || date -u -r "$SOURCE_DATE_EPOCH" +%Y-%m-%dT%H:%M:%SZ)
dateopt=--date=$date
jar --help 2>&1 | grep -q -- --date || dateopt=
# pack [-m MANIFEST] JAR DIR... writes JAR of the contents of each DIR, in
# sorted order, with MANIFEST's entries in its manifest, or with no manifest.
pack() {
	local mf=(--no-manifest) jar tmp
	if [ "$1" = -m ]; then
		mf=(--manifest "$2")
		shift 2
	fi
	jar=$1
	shift
	tmp=$(mktemp -d)
	for d; do cp -R "$d/." "$tmp/"; done
	(cd "$tmp" && find . -type f | LC_ALL=C sort | sed 's|^\./||' > "$tmp.list" &&
		jar --create $dateopt --file "$jar" "${mf[@]}" @"$tmp.list")
	rm -rf "$tmp" "$tmp.list"
}
# repack JAR OUT rewrites JAR as OUT with sorted entries and fixed times.
repack() {
	local tmp
	tmp=$(mktemp -d)
	(cd "$tmp" && jar xf "$1")
	if [ -f "$tmp/META-INF/MANIFEST.MF" ]; then
		mv "$tmp/META-INF/MANIFEST.MF" "$tmp.mf"
		(cd "$tmp" && find . -type f | LC_ALL=C sort | sed 's|^\./||' > "$tmp.list" &&
			jar --create $dateopt --file "$2" --manifest "$tmp.mf" @"$tmp.list")
	else
		(cd "$tmp" && find . -type f | LC_ALL=C sort | sed 's|^\./||' > "$tmp.list" &&
			jar --create $dateopt --file "$2" --no-manifest @"$tmp.list")
	fi
	rm -rf "$tmp" "$tmp.list" "$tmp.mf"
}

# kc-aa: its classes, and its sources with the generated stubs.
repack "$out/kc-aa.jar" "$dst/kc-aa.jar"
srcs=$(mktemp -d)
cp -R "$here/src/." "$srcs/"
cp -R "$here/../libkc/src/." "$srcs/"
mkdir -p "$srcs/io/github/barteo/kc/aa"
cp "$out/Stubs.kt" "$srcs/io/github/barteo/kc/aa/Stubs.kt"
cp "$root/LICENSE" "$srcs/LICENSE"
pack "$dst/kc-aa-sources.jar" "$srcs"
rm -rf "$srcs"

# kc-aa-api: the Analysis API, built from the Kotlin sources by jvm/aa-api,
# with the license and a notice of where it comes from.
kotlin_commit=$(sed -n 's/^KOTLIN_COMMIT=//p' "$here/../aa-api/build.sh")
kotlin_tag=$(sed -n 's/^KOTLIN_TAG=//p' "$here/../aa-api/build.sh")
cat > "$dst/NOTICE-kc-aa-api" <<-EOF
kc-aa-api is the Kotlin Analysis API's public API (the analysis-api,
analysis-internal-utils and analysis-api-platform-interface modules, a few
classes of analysis-api-impl-base and the references of
analysis-api-standalone-fir) compiled by kotlin-compiler-go's
jvm/aa-api/build.sh from the sources of JetBrains/kotlin at $kotlin_tag
($kotlin_commit), against org.jetbrains.kotlin:kotlin-compiler. The one
change to the sources is mechanical: calls of the inline service() and
serviceOrNull() helpers of IntelliJ core, whose bodies kotlin-compiler's
copy doesn't have, are getService calls.

Copyright 2010-2025 JetBrains s.r.o. and Kotlin Programming Language
contributors. Licensed under the Apache License, Version 2.0 (LICENSE).
EOF
meta=$(mktemp -d)
mkdir -p "$meta/META-INF"
cp "$root/LICENSE" "$meta/META-INF/LICENSE"
cp "$dst/NOTICE-kc-aa-api" "$meta/META-INF/NOTICE"
apiclasses=$(mktemp -d)
(cd "$apiclasses" && jar xf "$aa/kc-aa-api-$(sed -n 's/^VERSION=//p' "$here/../aa-api/build.sh").jar" && rm -f META-INF/MANIFEST.MF)
# A manifest of its own, as a jar has: Kotlin scripting's
# classpathFromClassloader, which detekt's tests take the class path of the
# code they analyze from, finds a jar by its META-INF/MANIFEST.MF, and
# missed kc-aa-api, whose classes such code then couldn't import.
printf 'Implementation-Title: kc-aa-api\nImplementation-Version: %s\n' "$KC_VERSION" > "$meta.mf"
pack -m "$meta.mf" "$dst/kc-aa-api.jar" "$apiclasses" "$meta"
pack "$dst/kc-aa-api-sources.jar" "$aa/src" "$meta"
rm -rf "$apiclasses" "$meta" "$meta.mf"

# libkc's sources: cmd/libkc, the JNI side, and the JVM side of it.
srcs=$(mktemp -d)
mkdir -p "$srcs/cmd/libkc"
cp "$root"/cmd/libkc/*.go "$srcs/cmd/libkc/"
cp -R "$here/../libkc/src/." "$srcs/"
cp "$root/LICENSE" "$srcs/LICENSE"
pack "$dst/libkc-sources.jar" "$srcs"
rm -rf "$srcs"

# libkc: the host's natives jar, and those of KC_NATIVES.
"$here/../libkc/natives.sh" "$out/$(cd "$out" && ls libkc.so libkc.dylib kc.dll 2>/dev/null | head -1)" \
	"$dst/natives/host.jar" >/dev/null
# Its platform is in its manifest; jar reads it, as the Git Bash of
# GitHub's Windows runners has no unzip.
mf=$(mktemp -d)
(cd "$mf" && jar xf "$dst/natives/host.jar" META-INF/MANIFEST.MF)
platform=$(sed -n 's/^Kc-Platform: *//p' "$mf/META-INF/MANIFEST.MF" | tr -d '\r')
rm -rf "$mf"
[ -n "$platform" ] || { echo "package.sh: no Kc-Platform in natives/host.jar's manifest" >&2; exit 1; }
mv "$dst/natives/host.jar" "$dst/natives/libkc-natives-$platform.jar"
if [ -n "${KC_NATIVES:-}" ]; then
	cp "$KC_NATIVES"/libkc-natives-*.jar "$dst/natives/"
fi
ls "$dst"/*.jar "$dst"/natives/*.jar
