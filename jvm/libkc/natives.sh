#!/usr/bin/env bash
# natives.sh packs a libkc that build.sh built into the jar of the Maven
# artifact io.github.barteo.kc:libkc:<version>:natives-<platform>: the
# library as io/github/barteo/kc/natives/<platform>/<name>, where KcNative
# looks for it on the class path (KcLibrary.kt), with its SHA-256 next to
# it as <name>.sha256.
#
#	jvm/libkc/natives.sh LIB OUT.jar [PLATFORM]
#
# PLATFORM is <os>-<arch>, os one of linux, macos, windows and arch one of
# x86_64, aarch64; by default the host's. The jar's entries have the time
# of SOURCE_DATE_EPOCH (default: the last commit's), so the same library
# makes the same jar.
set -euo pipefail

here=$(cd "$(dirname "$0")" && pwd)
lib=${1:?usage: natives.sh LIB OUT.jar [PLATFORM]}
jar=${2:?usage: natives.sh LIB OUT.jar [PLATFORM]}
platform=${3:-}
if [ -z "$platform" ]; then
	case $(uname -s) in
	Linux) os=linux ;;
	Darwin) os=macos ;;
	MINGW* | MSYS* | CYGWIN* | Windows_NT) os=windows ;;
	*) echo "natives.sh: unknown OS $(uname -s)" >&2; exit 1 ;;
	esac
	case $(uname -m) in
	x86_64 | amd64) arch=x86_64 ;;
	aarch64 | arm64) arch=aarch64 ;;
	*) echo "natives.sh: unknown architecture $(uname -m)" >&2; exit 1 ;;
	esac
	platform=$os-$arch
fi
epoch=${SOURCE_DATE_EPOCH:-$(git -C "$here" log -1 --format=%ct 2>/dev/null || echo 315532800)}

work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
dir=$work/io/github/barteo/kc/natives/$platform
mkdir -p "$dir" "$work/META-INF"
name=$(basename "$lib")
cp "$lib" "$dir/$name"
if command -v sha256sum >/dev/null; then
	sum=$(sha256sum "$lib" | cut -d' ' -f1)
else
	sum=$(shasum -a 256 "$lib" | cut -d' ' -f1)
fi
echo "$sum" > "$dir/$name.sha256"
cat > "$work/META-INF/MANIFEST.MF" <<-EOF
Manifest-Version: 1.0
Created-By: kotlin-compiler-go jvm/libkc/natives.sh
Kc-Platform: $platform

EOF
mkdir -p "$(dirname "$jar")"
jar=$(cd "$(dirname "$jar")" && pwd)/$(basename "$jar")
rm -f "$jar"
# jar --date is JDK 19 and later; an older jar writes the current time.
date=$(date -u -d "@$epoch" +%Y-%m-%dT%H:%M:%SZ 2>/dev/null || date -u -r "$epoch" +%Y-%m-%dT%H:%M:%SZ)
dateopt=--date=$date
jar --help 2>&1 | grep -q -- --date || dateopt=
(cd "$work" && jar --create $dateopt --file "$jar" --manifest META-INF/MANIFEST.MF io)
echo "$jar"
