#!/usr/bin/env bash
# build.sh builds the kc KSP backend: the Analysis API answered by kc
# through libkc (jvm/kc-aa/src), and the libkc it loads.
#
#	jvm/kc-aa/build.sh [test|stock|ksp|members|kotlinpoet]
#
# It writes build/kc-aa.jar and build/libkc.so (libkc.dylib on macOS,
# kc.dll on Windows: jvm/libkc/build.sh), and build/kc-ksp, the
# directory that tools/gradle/use-kc.init.gradle.kts takes as KC_KSP to run
# a Gradle build's KSP tasks on kc (gradle.sh tests it): the jar of
# loader/, which KSP's Gradle plugin calls, KSP's API, libkc as libkc.so
# (the name loader/ gives kc.lib on every platform), and in
# lib/ the KSP fork, kc-aa and their libraries. With "test" it then runs
# KSP's processing loop on the kc backend over test/slice, with a processor
# that prints the annotated symbols (test/PrintAnnotated.kt), and compares
# the output with test/slice/want.txt; then it runs Moshi's KSP codegen over
# test/moshi/src (test/RunKsp.kt) and compares what it generates with
# test/moshi/want, and Dagger's, Room's, Hilt's and kotlin-inject's (with
# kotlin-inject-anvil's) the same way, over
# test/{dagger,room,hilt,hilt-android,inject}/src, runs Moshi's and Dagger's
# in class loaders of one JVM (test/Loaders.java), checks incremental
# processing's dirty set over test/ic, what the class literals of a Java
# source and of a generated one name in each round (test/rounds), and that
# a run a processor fails (test/errors) reports the processor's errors
# only, and it lists the members of a library class that names a class
# missing from the class path (test/missing). "stock" does what "test"
# does, and then runs
# each on stock KSP 2.3.13 (its embeddable Analysis API, Kotlin 2.4) over
# the same sources: the processors' output must match the same want
# directories, and the slice's want.txt but for test/slice/stock.diff.
# It also runs test/dump/Dump.kt over test/dump/src on both and compares
# their outputs with each other.
# Room's jars come from Google's Maven repository (GOOGLE_MAVEN_REPO), the
# rest from Maven Central (MAVEN_REPO). hilt-android is an Android archive,
# whose classes.jar unzip extracts.
#
# "ksp" runs KSP's own unit tests (its kotlin-analysis-api test suite, with
# the processors of its test-utils) on the kc backend with ksptest/KspSuite.kt,
# writes build/ksptest/results.txt, and fails if a test test/ksp/pass.txt
# lists doesn't pass; KSP_UPDATE=1 rewrites pass.txt. KSP_TESTS=REGEX runs
# only the tests whose names match. test/ksp/skip.txt says why each other
# test fails. KSP_JAVA_OPTS adds JVM options (-Dkc.diagnostics prints kc's).
#
# "kotlinpoet" runs kotlinpoet's interop:ksp tests on kc and on stock KSP
# (test/kotlinpoet/Compilation.kt, docs/analysis-api.md step 20).
#
# "members" writes members.txt: each Analysis API member the KSP fork's
# bytecode uses, and whether kc answers it (gen/Members.kt).
#
# The symbol classes extend generated stubs (build/Stubs.kt, made by
# gen/GenStubs.kt) whose members throw UnsupportedOperationException("kc:
# Class.member"), so a member kc doesn't answer yet fails with its name; in
# KcMissing's lenient mode, a linter's (jvm/detekt), they return an empty
# value instead.
set -euo pipefail

here=$(cd "$(dirname "$0")" && pwd)
root=$(cd "$here/../.." && pwd)
out=$here/build
mkdir -p "$out"
export JAVA_TOOL_OPTIONS=${KC_JAVA_TOOL_OPTIONS:-}
java_home=${JAVA_HOME:-$(dirname "$(dirname "$(readlink -f "$(command -v javac)")")")}
# The Kotlin version of the Analysis API jar and of its libraries (jvm/aa-api).
kotlin_version=$(sed -n 's/^VERSION=//p' "$here/../aa-api/build.sh")

# The KSP fork, the Analysis API jar and their dependencies, built again
# when the scripts that build them change. The stamp is their contents'
# checksum, not their times: a checkout is newer than a CI cache of
# jvm/ksp/build restored under the same scripts' hash.
kspwork=$here/../ksp/build
kspstamp=$(cat "$here/../ksp/build.sh" "$here/../aa-api/build.sh" | cksum)
if [ ! -s "$kspwork/ksp-aa-kc.jar" ] || [ "$(cat "$kspwork/ksp-aa-kc.stamp" 2>/dev/null)" != "$kspstamp" ]; then
	"$here/../ksp/build.sh" "$kspwork" >/dev/null
	echo "$kspstamp" > "$kspwork/ksp-aa-kc.stamp"
fi
lib=$kspwork/aa/m2
m2=$kspwork/m2
aa=$kspwork/aa/kc-aa-api-${kotlin_version}.jar
runtime=$lib/kotlin-compiler-${kotlin_version}.jar:$lib/kotlin-stdlib-${kotlin_version}.jar:$lib/kotlin-reflect-${kotlin_version}.jar:$lib/kotlinx-coroutines-core-jvm-1.8.0.jar:$lib/annotations-23.0.0.jar
deps=$aa:$runtime:$lib/caffeine-2.9.3.jar:$kspwork/ksp-aa-kc.jar
deps=$deps:$kspwork/symbol-processing-api.jar:$m2/symbol-processing-common-deps-2.3.13.jar
deps=$deps:$m2/kotlinx-serialization-core-jvm-1.6.3.jar:$m2/kotlinx-serialization-json-jvm-1.6.3.jar
kotlinc() { java -Xmx3g -cp "$runtime" org.jetbrains.kotlin.cli.jvm.K2JVMCompiler -no-stdlib -no-reflect "$@"; }

optins="-opt-in=org.jetbrains.kotlin.psi.KtExperimentalApi -opt-in=org.jetbrains.kotlin.psi.KtImplementationDetail -opt-in=org.jetbrains.kotlin.config.CompilerConfiguration.Internals -opt-in=org.jetbrains.kotlin.compiler.plugin.ExperimentalCompilerApi -opt-in=org.jetbrains.kotlin.CoreEnvironmentDeprecation"
for m in KaImplementationDetail KaExperimentalApi KaNonPublicApi KaIdeApi KaPlatformInterface KaContextParameterApi KaSpiExtensionPoint; do
	optins="$optins -opt-in=org.jetbrains.kotlin.analysis.api.$m"
done

# libkc, under the host's name for it.
libkc=$("$here/../libkc/build.sh" "$out")

# The stubs of the Analysis API classes kc implements.
stubbed=(
	symbols.KaFileSymbol symbols.KaNamedClassSymbol symbols.KaNamedFunctionSymbol
	symbols.KaKotlinPropertySymbol symbols.KaConstructorSymbol symbols.KaValueParameterSymbol
	symbols.KaTypeParameterSymbol symbols.KaEnumEntrySymbol symbols.KaTypeAliasSymbol
	symbols.KaPropertyGetterSymbol symbols.KaPropertySetterSymbol symbols.KaReceiverParameterSymbol
	symbols.KaJavaFieldSymbol symbols.KaPackageSymbol symbols.KaBackingFieldSymbol
	symbols.KaDestructuringDeclarationSymbol symbols.KaSyntheticJavaPropertySymbol symbols.KaAnonymousObjectSymbol
	symbols.KaContextParameterSymbol
	types.KaUsualClassType types.KaClassErrorType types.KaFunctionType types.KaTypeParameterType
	types.KaFlexibleType types.KaDefinitelyNotNullType types.KaErrorType
	annotations.KaAnnotation projectStructure.KaSourceModule projectStructure.KaLibraryModule
	symbols.pointers.KaSymbolPointer
	symbols.KaLocalVariableSymbol symbols.KaAnonymousFunctionSymbol
	resolution.KaSimpleFunctionCall resolution.KaDelegatedPropertyCall resolution.KaSimpleVariableAccessCall resolution.KaPartiallyAppliedSymbol
	resolution.KaSuccessCallInfo resolution.KaErrorCallInfo resolution.KaExplicitReceiverValue resolution.KaImplicitReceiverValue
	resolution.KaSmartCastedReceiverValue signatures.KaFunctionSignature signatures.KaVariableSignature
)
rm -rf "$out/gen"
kotlinc -cp "$runtime" -d "$out/gen" "$here/gen/GenStubs.kt" 2>&1 | grep -v '^warning' || true
java -cp "$out/gen:$runtime:$aa:$lib/caffeine-2.9.3.jar" GenStubsKt "$out/Stubs.kt" \
	$(printf 'org.jetbrains.kotlin.analysis.api.%s ' "${stubbed[@]}")

# The backend.
classes=$out/classes
rm -rf "$classes"
mkdir -p "$classes"
# The JNI bridge's KcBridge is Java, as it must name no class outside the
# JDK (jvm/libkc/compile.sh); the rest of it is compiled with the backend.
javac --release 17 -d "$classes" $(find "$here/../libkc/src" -name '*.java')
kotlinc -cp "$deps:$classes" -d "$classes" -module-name kc-aa -jvm-target 17 -jvm-default=enable $optins \
	-nowarn "$out/Stubs.kt" $(find "$here/src" "$here/../libkc/src" -name '*.kt')
cp -R "$here/src/META-INF" "$classes/"
cp "$root/psi/kinds.txt" "$classes/io/github/barteo/kc/aa/kinds.txt"
# The manifest names kc-aa's version: KC_VERSION, as the release names it
# (2.5.0-1), or else <kotlin>-SNAPSHOT.
version=${KC_VERSION:-$(sed -n 's/^  KOTLIN_VERSION: *//p' "$root/.github/workflows/pr-checks.yml")-SNAPSHOT}
printf 'Implementation-Title: kc-aa\nImplementation-Version: %s\nImplementation-Vendor: kotlin-compiler-go\n' "$version" > "$out/manifest.txt"
rm -f "$out/kc-aa.jar"
(cd "$classes" && jar cfm "$out/kc-aa.jar" "$out/manifest.txt" .)
echo "$out/kc-aa.jar"

# build/kc-ksp. Its lib/ has no class of the jars a processor shares with
# KSP, so it is the same whether its class loader or its parent comes first.
home=$out/kc-ksp
rm -rf "$home" "$out/loader-classes"
mkdir -p "$home/lib" "$out/loader-classes"
javac --release 17 -cp "$m2/symbol-processing-common-deps-2.3.13.jar" -d "$out/loader-classes" \
	"$here/loader/com/google/devtools/ksp/impl/KSPLoader.java"
(cd "$out/loader-classes" && jar cf "$home/kc-ksp-loader.jar" .)
cp "$kspwork/symbol-processing-api.jar" "$home/"
cp "$libkc" "$home/libkc.so"
cp "$out/kc-aa.jar" "$kspwork/ksp-aa-kc.jar" "$aa" "$lib/kotlin-compiler-${kotlin_version}.jar" "$lib/kotlin-reflect-${kotlin_version}.jar" \
	"$lib/kotlinx-coroutines-core-jvm-1.8.0.jar" "$lib/annotations-23.0.0.jar" "$lib/caffeine-2.9.3.jar" \
	"$m2/kotlinx-serialization-core-jvm-1.6.3.jar" "$m2/kotlinx-serialization-json-jvm-1.6.3.jar" "$home/lib/"
echo "$home"

MAVEN=${MAVEN_REPO:-https://repo1.maven.org/maven2}
GMAVEN=${GOOGLE_MAVEN_REPO:-https://dl.google.com/dl/android/maven2}
mkdir -p "$out/m2"
# fetch PATH [REPO] downloads PATH from REPO (Maven Central by default)
# into build/m2.
fetch() {
	local path=$1 repo=${2:-$MAVEN} dst=$out/m2/$(basename "$1")
	[ -s "$dst" ] && return
	for i in 1 2 3 4 5 6 7 8; do
		curl -sSfL -o "$dst.tmp" "$repo/$path" && mv "$dst.tmp" "$dst" && return
		sleep $((i * 3))
	done
	echo "build.sh: can't download $repo/$path" >&2
	exit 1
}
# jars GROUP:ARTIFACT:VERSION... fetches those jars, androidx's from
# Google's Maven repository, and prints their class path, ":"-prefixed.
jars() {
	local c g a v repo cp=
	for c; do
		IFS=: read -r g a v <<< "$c"
		repo=$MAVEN
		[[ $g == androidx.* ]] && repo=$GMAVEN
		fetch "${g//.//}/$a/$v/$a-$v.jar" "$repo"
		cp=$cp:$out/m2/$a-$v.jar
	done
	echo "$cp"
}
# aar GROUP:ARTIFACT:VERSION fetches that Android archive and prints the
# path of its classes.jar.
aar() {
	local g a v
	IFS=: read -r g a v <<< "$1"
	fetch "${g//.//}/$a/$v/$a-$v.aar"
	[ -s "$out/m2/$a-$v-classes.jar" ] || unzip -p "$out/m2/$a-$v.aar" classes.jar > "$out/m2/$a-$v-classes.jar"
	echo "$out/m2/$a-$v-classes.jar"
}

mode=${1:-}
if [ "$mode" = members ]; then
	# members.txt: the Analysis API members the KSP fork uses, and which kc answers.
	rm -rf "$out/members"
	kotlinc -cp "$runtime" -d "$out/members" "$here/gen/Members.kt" 2>&1 | grep -v '^warning' || true
	java -cp "$out/members:$out/kc-aa.jar:$deps" MembersKt "$here/members.txt" "$kspwork/ksp-aa-kc.jar" "$out/kc-aa.jar"
	grep '^# total' "$here/members.txt"
	exit 0
fi
# kotlinpoet's interop:ksp tests (TestProcessorTest, KsTypesTest), from
# its sources at KOTLINPOET_TAG, on a stand-in for kotlin-compile-testing
# (test/kotlinpoet/Compilation.kt) that runs KSP alone: on kc, then on
# stock KSP 2.3.13.
if [ "$mode" = kotlinpoet ]; then
	tag=${KOTLINPOET_TAG:-2.4.0}
	kp=$out/kotlinpoet
	[ -d "$kp/src-$tag" ] || git clone -q --depth 1 -b "$tag" https://github.com/square/kotlinpoet.git "$kp/src-$tag"
	t=$kp/src-$tag/interop/ksp/test-processor/src
	poet=$(jars com.squareup:kotlinpoet-jvm:$tag com.squareup:kotlinpoet-ksp:$tag)
	junit=$(jars junit:junit:4.13.2 org.hamcrest:hamcrest-core:1.3 com.willowtreeapps.assertk:assertk-jvm:0.28.1 \
		com.willowtreeapps.opentest4k:opentest4k-jvm:1.3.0 org.opentest4j:opentest4j:1.3.0 \
		org.jetbrains.kotlin:kotlin-test:${kotlin_version} org.jetbrains.kotlin:kotlin-test-junit:${kotlin_version})
	stockcp=$(jars com.google.devtools.ksp:symbol-processing-aa-embeddable:2.3.13 com.google.devtools.ksp:symbol-processing-api:2.3.13 \
		com.google.devtools.ksp:symbol-processing-common-deps:2.3.13 org.jetbrains.kotlin:kotlin-stdlib:${kotlin_version})
	stockcp=$stockcp:$(jars org.jetbrains.intellij.deps.kotlinx:kotlinx-coroutines-core-jvm:1.8.0-intellij-14)
	rm -rf "$kp/proc" "$kp/tests" "$kp/shim-kc" "$kp/shim-stock" "$kp/work"
	kotlinc -cp "$deps$poet$(jars com.google.auto.service:auto-service-annotations:1.1.1)" -d "$kp/proc" -jvm-target 17 -nowarn \
		$(find "$t/main" -name '*.kt')
	kotlinc -cp "$deps$poet$junit:$kp/proc" -d "$kp/shim-kc" -jvm-target 17 -nowarn "$here/test/kotlinpoet/Compilation.kt"
	kotlinc -cp "${stockcp#:}" -d "$kp/shim-stock" -jvm-target 17 -nowarn \
		"$here/test/kotlinpoet/Compilation.kt"
	kotlinc -cp "$deps$poet$junit:$kp/proc:$kp/shim-kc" -d "$kp/tests" -jvm-target 17 -nowarn $(find "$t/test" -name '*.kt')
	classes="com.squareup.kotlinpoet.ksp.test.processor.TestProcessorTest com.squareup.kotlinpoet.ksp.test.processor.KsTypesTest"
	sources=$lib/kotlin-stdlib-${kotlin_version}.jar:$kp/proc${poet}
	mkdir -p "$kp/work"
	(cd "$kp/work" && LD_PRELOAD=$java_home/lib/libjsig.so java -Xss8m ${KSP_JAVA_OPTS:-} -Dksp.backend=kc -Dkc.lib="$libkc" \
		-Didea.home.path="$out" -Dkotlinpoet.classpath="$sources" \
		-cp "$kp/shim-kc:$kp/tests:$kp/proc:$out/kc-aa.jar:$deps$poet$junit" org.junit.runner.JUnitCore $classes > "$kp/kc.txt" 2>&1) || true
	(cd "$kp/work" && java -Dkotlinpoet.classpath="$sources" -cp "$kp/shim-stock:$kp/tests:$kp/proc:$lib/kotlin-stdlib-${kotlin_version}.jar${stockcp}${poet}${junit}" \
		org.junit.runner.JUnitCore $classes > "$kp/stock.txt" 2>&1) || true
	for b in kc stock; do
		echo "kotlinpoet: $b: $(grep -E '^(OK|Tests run)' "$kp/$b.txt")"
		grep -E '^[0-9]+\) ' "$kp/$b.txt" | sed "s/^/kotlinpoet: $b: /"
	done
	exit 0
fi
if [ "$mode" = ksp ]; then
	ksp=$kspwork/ksp
	kt=$out/ksptest
	rm -rf "$kt/classes"
	mkdir -p "$kt/classes"
	# The test processors: test-utils' and kotlin-analysis-api's own.
	kotlinc -cp "$deps" -d "$kt/classes" -jvm-target 17 -jvm-default=enable $optins -nowarn \
		$(find "$ksp/test-utils/src/main/kotlin" "$ksp/kotlin-analysis-api/src/test/kotlin/com/google/devtools/ksp/processor" -name '*.kt') \
		"$here/ksptest/KspSuite.kt"
	LD_PRELOAD=$java_home/lib/libjsig.so java -Xss8m ${KSP_JAVA_OPTS:-} -Dksp.backend=kc -Dkc.lib="$libkc" -Didea.home.path="$out" \
		-Dksptest.stdlib="$lib/kotlin-stdlib-${kotlin_version}.jar" -Dksptest.annotations="$lib/annotations-23.0.0.jar" \
		-cp "$kt/classes:$out/kc-aa.jar:$deps" KspSuiteKt "$ksp" "$kt/work" "$kt/results.txt" \
		"$lib/kotlin-compiler-${kotlin_version}.jar:$lib/kotlin-stdlib-${kotlin_version}.jar:$lib/kotlin-reflect-${kotlin_version}.jar:$lib/kotlinx-coroutines-core-jvm-1.8.0.jar:$lib/annotations-23.0.0.jar" \
		${KSP_TESTS:-} 2> "$kt/suite.log"
	[ -n "${KSP_TESTS:-}" ] && exit 0
	awk '$1 == "PASS" { print $2 }' "$kt/results.txt" | sort > "$kt/pass.txt"
	if [ "${KSP_UPDATE:-}" = 1 ]; then
		cp "$kt/pass.txt" "$here/test/ksp/pass.txt"
	fi
	lost=$(comm -23 "$here/test/ksp/pass.txt" "$kt/pass.txt")
	new=$(comm -13 "$here/test/ksp/pass.txt" "$kt/pass.txt")
	[ -z "$new" ] || echo "ksp: newly passing (KSP_UPDATE=1 records them):" $new
	if [ -n "$lost" ]; then
		echo "ksp: no longer passing:" $lost >&2
		exit 1
	fi
	# Every test that doesn't pass has a reason in skip.txt.
	missing=$(awk '$1 != "PASS" { print $2 }' "$kt/results.txt" | sort | comm -23 - <(cut -d: -f1 "$here/test/ksp/skip.txt" | sort))
	[ -z "$missing" ] || echo "ksp: failing without a reason in test/ksp/skip.txt:" $missing
	echo "ksp: ok ($(wc -l < "$kt/pass.txt") pass)"
	exit 0
fi
[ "$mode" = test ] || [ "$mode" = stock ] || exit 0

# The symbols PrintAnnotated prints (see its doc comment).
slice=(a.Marker a.Other kotlin.Suppress e.Args e.Inner kotlin.Deprecated java.beans.JavaBean
	decls:kotlin.ReplaceWith decls:kotlin.coroutines.AbstractCoroutineContextKey decls:java.util.AbstractMap.SimpleEntry decls:java.lang.Thread.State decls:b.E decls:kotlin.DeprecationLevel
	decls:f.Strings members:f.Strings members:f.Base members:f.Bag:get,size,toString members:f.Table:equals,get,remove,containsKey,putAll members:f.Names:contains,remove,toString,addAll members:f.Both:run decls:java.util.AbstractMap decls:java.util.AbstractList assign:f.Assign sealed:f.Shape
	overrides:f.Strings#get:f.Named#get overrides:f.Strings#get:f.Source#get overrides:f.Strings#name:f.Source#get
	package:g package:kotlin.collections:listOf,lastIndex,ArrayList,List,emptyList,AbstractList package:java.util.function:Supplier
	fun:kotlin.collections.listOf fun:g.top prop:kotlin.collections.lastIndex prop:kotlin.coroutines.intrinsics.COROUTINE_SUSPENDED prop:g.topProp alias:g.Holder jvm:h.Sigs annots:a.Targets entries:b.E entries:b.Level entries:b.Step a.OnField a.FieldOrFun a.Anywhere)
rm -rf "$out/test-classes" "$out/slice"
kotlinc -cp "$deps:$out/kc-aa.jar" -d "$out/test-classes" -jvm-target 17 -nowarn "$here/test/PrintAnnotated.kt"
LD_PRELOAD=$java_home/lib/libjsig.so java -Dksp.backend=kc -Dkc.lib="$libkc" \
	-Dkc.stdlib="$lib/kotlin-stdlib-${kotlin_version}.jar" -Didea.home.path="$out" \
	-cp "$out/test-classes:$out/kc-aa.jar:$deps" PrintAnnotatedKt "$here/test/slice/src" "$out/slice" "${slice[@]}" \
	> "$out/slice.txt"
diff -u "$here/test/slice/want.txt" "$out/slice.txt"
echo "slice: ok"

# Moshi's codegen, a real processor, from Maven Central.
# Stock KSP and RunKsp built against it.
if [ "$mode" = stock ]; then
	stockcp=
	for jar in com/google/devtools/ksp/symbol-processing-aa-embeddable/2.3.13/symbol-processing-aa-embeddable-2.3.13.jar \
		com/google/devtools/ksp/symbol-processing-api/2.3.13/symbol-processing-api-2.3.13.jar \
		com/google/devtools/ksp/symbol-processing-common-deps/2.3.13/symbol-processing-common-deps-2.3.13.jar \
		org/jetbrains/kotlin/kotlin-stdlib/${kotlin_version}/kotlin-stdlib-${kotlin_version}.jar \
		org/jetbrains/intellij/deps/kotlinx/kotlinx-coroutines-core-jvm/1.8.0-intellij-14/kotlinx-coroutines-core-jvm-1.8.0-intellij-14.jar; do
		fetch "$jar"
		stockcp=$stockcp:$out/m2/$(basename "$jar")
	done
	rm -rf "$out/runksp-stock"
	kotlinc -cp "${stockcp#:}" -d "$out/runksp-stock" -jvm-target 17 -nowarn \
		"$here/test/RunKsp.kt"
	# The slice on stock KSP differs from want.txt only as recorded in
	# test/slice/stock.diff: the [] that google/ksp's main, past 2.3.13
	# and in the fork, adds for a vararg parameter without arguments
	# (docs/analysis-api.md, steps 10, 29 and 30).
	rm -rf "$out/test-classes-stock" "$out/stock-slice"
	kotlinc -cp "${stockcp#:}" -d "$out/test-classes-stock" -jvm-target 17 -nowarn \
		"$here/test/PrintAnnotated.kt"
	java -Dkc.stdlib="$lib/kotlin-stdlib-${kotlin_version}.jar" -cp "$out/test-classes-stock$stockcp" \
		PrintAnnotatedKt "$here/test/slice/src" "$out/stock-slice" "${slice[@]}" > "$out/stock-slice.txt"
	{ diff "$here/test/slice/want.txt" "$out/stock-slice.txt" || true; } | grep '^[<>]' > "$out/stock-slice.diff" || true
	diff -u "$here/test/slice/stock.diff" "$out/stock-slice.diff"
	echo "slice: stock KSP differs as recorded"
fi
# stock NAME SRC LIBS PROCS [JAVA_OPTS] runs PROCS on stock KSP over SRC,
# with libraries LIBS, and compares the output with test/NAME/want.
stock() {
	[ "$mode" = stock ] || return 0
	rm -rf "$out/stock-$1"
	java ${5:-} -cp "$out/runksp-stock$4$stockcp" RunKspKt "$2" "$out/stock-$1" "$3" > "$out/stock-$1.txt"
	rm -rf "$out/stock-$1/caches" "$out/stock-$1/classes"
	diff -ru "$here/test/$1/want" "$out/stock-$1"
	echo "$1: stock KSP ok"
}

procs=
for jar in com/squareup/moshi/moshi-kotlin-codegen/1.15.2/moshi-kotlin-codegen-1.15.2.jar \
	com/squareup/moshi/moshi/1.15.2/moshi-1.15.2.jar \
	com/squareup/okio/okio-jvm/3.7.0/okio-jvm-3.7.0.jar \
	com/squareup/kotlinpoet/1.13.2/kotlinpoet-1.13.2.jar \
	com/squareup/kotlinpoet-ksp/1.13.2/kotlinpoet-ksp-1.13.2.jar \
	com/google/guava/guava/30.1.1-jre/guava-30.1.1-jre.jar \
	org/ow2/asm/asm/9.3/asm-9.3.jar; do
	fetch "$jar"
	procs=$procs:$out/m2/$(basename "$jar")
done

moshiprocs=$procs
rm -rf "$out/runksp-classes" "$out/moshi"
kotlinc -cp "$deps:$out/kc-aa.jar" -d "$out/runksp-classes" -jvm-target 17 -nowarn "$here/test/RunKsp.kt"
LD_PRELOAD=$java_home/lib/libjsig.so java -Dksp.backend=kc -Dkc.lib="$libkc" -Didea.home.path="$out" \
	-cp "$out/runksp-classes:$out/kc-aa.jar:$deps$procs" RunKspKt \
	"$here/test/moshi/src" "$out/moshi" "$lib/kotlin-stdlib-${kotlin_version}.jar:$out/m2/moshi-1.15.2.jar:$out/m2/okio-jvm-3.7.0.jar" \
	> "$out/moshi.txt"
rm -rf "$out/moshi/caches"
diff -ru "$here/test/moshi/want" "$out/moshi"
echo "moshi: ok"
# Incremental processing (icrun): Moshi's codegen over a copy of
# test/ic/src, then, test/ic/edit copied over it, again with KSP told which
# files were modified. The second run's dirty set, from KSP's log, must be
# test/ic/dirty.txt, and its outputs those of a clean run over the edited
# sources. On stock KSP (in "stock" mode) the dirty set differs from
# dirty.txt only as recorded in test/ic/stock.diff (docs/analysis-api.md,
# "Incremental lookups"): n/Label.kt, which no processor reads and no
# processed file names, is clean on both.
iclibs=$lib/kotlin-stdlib-${kotlin_version}.jar:$out/m2/moshi-1.15.2.jar:$out/m2/okio-jvm-3.7.0.jar
# icrun DIR JAVA... runs the test in DIR with the command JAVA... (a java
# with its options and class path) and writes DIR/dirty.txt.
icrun() {
	local d=$1 f mod=
	shift
	rm -rf "$d"
	mkdir -p "$d"
	cp -r "$here/test/ic/src" "$d/src"
	"$@" -Dksp.incremental=true -Dksp.incrementalLog=true RunKspKt "$d/src" "$d/out" "$iclibs" > "$d/first.txt"
	grep -q '^Dirty / All: 100.00%$' "$d/out/caches/logs/kspDirtySet.log"
	cp -r "$here/test/ic/edit/." "$d/src"
	for f in $(cd "$here/test/ic/edit" && find . -type f | sort); do
		mod=$mod:$d/src/${f#./}
	done
	"$@" -Dksp.incremental=true -Dksp.incrementalLog=true -Dksp.modified="${mod#:}" RunKspKt "$d/src" "$d/out" "$iclibs" \
		> "$d/second.txt"
	awk '/^=== Build/ { n = 0; delete s } /^Dirty:$/ { d = 1; next } d && /^ / { s[n++] = $1; next } { d = 0 }
		END { for (i = 0; i < n; i++) print s[i] }' "$d/out/caches/logs/kspDirtySet.log" | sort > "$d/dirty.txt"
	"$@" RunKspKt "$d/src" "$d/clean" "$iclibs" > "$d/clean.txt"
	rm -rf "$d/out/caches" "$d/clean/caches"
	diff -ru "$d/clean" "$d/out"
}
icrun "$out/ic" env LD_PRELOAD="$java_home/lib/libjsig.so" java -Dksp.backend=kc -Dkc.lib="$libkc" -Didea.home.path="$out" \
	-cp "$out/runksp-classes:$out/kc-aa.jar:$deps$procs"
diff -u "$here/test/ic/dirty.txt" "$out/ic/dirty.txt"
echo "incremental: ok ($(wc -l < "$out/ic/dirty.txt") of $(find "$here/test/ic/src" -type f | wc -l) files dirty)"
if [ "$mode" = stock ]; then
	icrun "$out/stock-ic" java -cp "$out/runksp-stock$procs$stockcp"
	{ diff "$here/test/ic/dirty.txt" "$out/stock-ic/dirty.txt" || true; } | grep '^[<>]' > "$out/stock-ic.diff" || true
	diff -u "$here/test/ic/stock.diff" "$out/stock-ic.diff"
	echo "incremental: stock KSP differs as recorded"
fi
stock moshi "$here/test/moshi/src" "$lib/kotlin-stdlib-${kotlin_version}.jar:$out/m2/moshi-1.15.2.jar:$out/m2/okio-jvm-3.7.0.jar" "$procs"

# Dagger's KSP processor (XProcessing) over test/dagger/src. Its jars come
# first: kotlin-compiler bundles an older Guava, and KSP proper would load
# processors in a class loader of their own.
procs=
for jar in com/google/dagger/dagger-compiler/2.59.2/dagger-compiler-2.59.2.jar \
	com/google/dagger/dagger-spi/2.59.2/dagger-spi-2.59.2.jar \
	com/google/dagger/dagger/2.59.2/dagger-2.59.2.jar \
	javax/inject/javax.inject/1/javax.inject-1.jar \
	jakarta/inject/jakarta.inject-api/2.0.1/jakarta.inject-api-2.0.1.jar \
	com/google/code/findbugs/jsr305/3.0.2/jsr305-3.0.2.jar \
	com/google/guava/guava/33.0.0-jre/guava-33.0.0-jre.jar \
	com/google/guava/failureaccess/1.0.2/failureaccess-1.0.2.jar \
	com/squareup/javapoet/1.13.0/javapoet-1.13.0.jar \
	com/squareup/kotlinpoet/1.11.0/kotlinpoet-1.11.0.jar \
	com/google/googlejavaformat/google-java-format/1.33.0/google-java-format-1.33.0.jar \
	org/jetbrains/kotlin/kotlin-metadata-jvm/2.2.20/kotlin-metadata-jvm-2.2.20.jar; do
	fetch "$jar"
	procs=$procs:$out/m2/$(basename "$jar")
done
rm -rf "$out/dagger"
LD_PRELOAD=$java_home/lib/libjsig.so java -Dksp.backend=kc -Dkc.lib="$libkc" -Didea.home.path="$out" \
	-cp "$out/runksp-classes$procs:$out/kc-aa.jar:$deps" RunKspKt \
	"$here/test/dagger/src" "$out/dagger" \
	"$lib/kotlin-stdlib-${kotlin_version}.jar:$out/m2/dagger-2.59.2.jar:$out/m2/javax.inject-1.jar:$out/m2/jakarta.inject-api-2.0.1.jar" \
	> "$out/dagger.txt"
rm -rf "$out/dagger/caches"
diff -ru "$here/test/dagger/want" "$out/dagger"
echo "dagger: ok"
stock dagger "$here/test/dagger/src" \
	"$lib/kotlin-stdlib-${kotlin_version}.jar:$out/m2/dagger-2.59.2.jar:$out/m2/javax.inject-1.jar:$out/m2/jakarta.inject-api-2.0.1.jar" "$procs"

# Moshi's and Dagger's runs in one JVM, each in a class loader of its own
# (test/Loaders.java), as a build tool's daemon has a class loader for each
# KSP class path: both at once, and then Moshi's again in a new class
# loader after those two are dropped, as the daemon's next build runs it.
# The class loaders share the one libkc a JVM loads, which closes what a
# dropped class loader left open.
rm -rf "$out/loaders" "$out/loaders-classes"
javac -d "$out/loaders-classes" "$here/test/Loaders.java"
moshirun=("$out/runksp-classes:$out/kc-aa.jar:$deps$moshiprocs" "$here/test/moshi/src")
moshilibs=$lib/kotlin-stdlib-${kotlin_version}.jar:$out/m2/moshi-1.15.2.jar:$out/m2/okio-jvm-3.7.0.jar
LD_PRELOAD=$java_home/lib/libjsig.so java -Dksp.backend=kc -Dkc.lib="$libkc" -Didea.home.path="$out" \
	-Djava.awt.headless=true -XX:SoftRefLRUPolicyMSPerMB=0 -cp "$out/loaders-classes" Loaders \
	"$out/kc-aa.jar:$lib/kotlin-stdlib-${kotlin_version}.jar" \
	"${moshirun[@]}" "$out/loaders/moshi" "$moshilibs" \
	"$out/runksp-classes$procs:$out/kc-aa.jar:$deps" "$here/test/dagger/src" "$out/loaders/dagger" \
	"$lib/kotlin-stdlib-${kotlin_version}.jar:$out/m2/dagger-2.59.2.jar:$out/m2/javax.inject-1.jar:$out/m2/jakarta.inject-api-2.0.1.jar" \
	"${moshirun[@]}" "$out/loaders/moshi-again" "$moshilibs" > "$out/loaders.txt"
rm -rf "$out"/loaders/*/caches
diff -ru "$here/test/moshi/want" "$out/loaders/moshi"
diff -ru "$here/test/dagger/want" "$out/loaders/dagger"
diff -ru "$here/test/moshi/want" "$out/loaders/moshi-again"
echo "loaders: ok"

# Room's processor (XProcessing, KotlinPoet output) over test/room/src,
# and Hilt's with Dagger's over test/hilt/src: the class paths Gradle
# resolves for room-compiler 2.8.4 and hilt-compiler 2.59.2, but for KSP's
# API and the Kotlin standard library, which KSP provides. On kc, Room's
# kotlinx-serialization is the one KSP's fork already has.
# The database's @ConstructedBy names an expect object, whose actual one
# Room generates.
roomlibs=$lib/kotlin-stdlib-${kotlin_version}.jar$(jars androidx.room:room-runtime-jvm:2.8.4 androidx.room:room-common-jvm:2.8.4 \
	androidx.collection:collection-jvm:1.5.0 androidx.sqlite:sqlite-jvm:2.6.2 androidx.annotation:annotation-jvm:1.9.1 \
	org.jetbrains.kotlinx:kotlinx-coroutines-core-jvm:1.8.1 org.jetbrains:annotations:23.0.0)
procs=$(jars androidx.room:room-migration-jvm:2.8.4 androidx.room:room-common-jvm:2.8.4 androidx.room:room-external-antlr:2.8.4 \
	androidx.room:room-compiler-processing:2.8.4 androidx.room:room-compiler:2.8.4 com.google.auto:auto-common:1.2.1 \
	com.google.auto.value:auto-value-annotations:1.6.3 com.intellij:annotations:12.0 com.squareup:kotlinpoet-javapoet:2.0.0 \
	com.squareup:javapoet:1.13.0 commons-codec:commons-codec:1.15 org.jetbrains.kotlin:kotlin-metadata-jvm:2.2.0 \
	com.squareup:kotlinpoet-jvm:2.0.0 org.jetbrains.kotlin:kotlin-reflect:2.0.10 androidx.annotation:annotation-jvm:1.9.1 \
	org.xerial:sqlite-jdbc:3.41.2.2 com.google.guava:guava:33.2.1-jre org.jspecify:jspecify:1.0.0 org.jetbrains:annotations:13.0 \
	com.google.guava:failureaccess:1.0.2 com.google.code.findbugs:jsr305:3.0.2 org.checkerframework:checker-qual:3.42.0 \
	com.google.errorprone:error_prone_annotations:2.26.1)
serialization=$(jars org.jetbrains.kotlinx:kotlinx-serialization-core-jvm:1.8.1 org.jetbrains.kotlinx:kotlinx-serialization-json-jvm:1.8.1)
rm -rf "$out/room"
LD_PRELOAD=$java_home/lib/libjsig.so java -Dksp.backend=kc -Dkc.lib="$libkc" -Didea.home.path="$out" \
	-cp "$out/runksp-classes$procs:$out/kc-aa.jar:$deps" RunKspKt "$here/test/room/src" "$out/room" "$roomlibs" \
	> "$out/room.txt"
rm -rf "$out/room/caches" "$out/room/classes"
diff -ru "$here/test/room/want" "$out/room"
echo "room: ok"
stock room "$here/test/room/src" "$roomlibs" "$procs$serialization"

hiltlibs=$lib/kotlin-stdlib-${kotlin_version}.jar$(jars com.google.dagger:hilt-core:2.59.2 com.google.dagger:dagger:2.59.2 \
	com.google.code.findbugs:jsr305:3.0.2 jakarta.inject:jakarta.inject-api:2.0.1 javax.inject:javax.inject:1 org.jspecify:jspecify:1.0.0)
procs=$(jars com.google.dagger:hilt-compiler:2.59.2 com.google.dagger:dagger-compiler:2.59.2 com.google.dagger:dagger-spi:2.59.2 \
	com.google.dagger:dagger:2.59.2 com.google.googlejavaformat:google-java-format:1.33.0 com.google.guava:guava:33.0.0-jre \
	com.google.code.findbugs:jsr305:3.0.2 com.google.guava:failureaccess:1.0.2 com.squareup:javapoet:1.13.0 \
	javax.inject:javax.inject:1 net.ltgt.gradle.incap:incap:0.2 org.jetbrains.kotlin:kotlin-metadata-jvm:2.2.20 \
	com.squareup:kotlinpoet:1.11.0 org.jetbrains.kotlin:kotlin-reflect:1.6.10 org.jetbrains.kotlin:kotlin-stdlib-jdk8:1.8.0 \
	org.jetbrains.kotlin:kotlin-stdlib-jdk7:1.8.0 jakarta.inject:jakarta.inject-api:2.0.1 org.jspecify:jspecify:1.0.0 \
	org.checkerframework:checker-compat-qual:2.5.3 org.checkerframework:checker-qual:3.41.0 \
	com.google.errorprone:error_prone_annotations:2.23.0 org.jetbrains:annotations:13.0)
rm -rf "$out/hilt"
LD_PRELOAD=$java_home/lib/libjsig.so java -Dksp.backend=kc -Dkc.lib="$libkc" -Didea.home.path="$out" \
	-cp "$out/runksp-classes$procs:$out/kc-aa.jar:$deps" RunKspKt "$here/test/hilt/src" "$out/hilt" "$hiltlibs" \
	> "$out/hilt.txt"
rm -rf "$out/hilt/caches" "$out/hilt/classes"
diff -ru "$here/test/hilt/want" "$out/hilt"
echo "hilt: ok"
stock hilt "$here/test/hilt/src" "$hiltlibs" "$procs"

# Hilt's Android processors over test/hilt-android/src, with the options
# Hilt's Gradle plugin passes: @AndroidEntryPoint and @HiltAndroidApp
# without a base class, which Hilt reads from the annotation's default
# (Void.class) in hilt-android's class file, and the Java sources Hilt
# generates for a @HiltViewModel and a non-public module, whose class
# literals name Kotlin source classes. test/hilt-android/stubs stands in
# for the Android classes Hilt looks up. A library and a source root that
# don't exist are listed, as a build lists an output directory nothing is
# written to and a source set without sources.
rm -rf "$out/hilt-android" "$out/hilt-android-stubs"
mkdir -p "$out/hilt-android-stubs"
javac -d "$out/hilt-android-stubs" $(find "$here/test/hilt-android/stubs" -name '*.java')
androidlibs=$hiltlibs:$(aar com.google.dagger:hilt-android:2.59.2):$out/hilt-android-stubs:$out/hilt-android-missing
androidsrc=$here/test/hilt-android/src:$here/test/hilt-android/missing
androidopts="-Dksp.arg.dagger.hilt.android.internal.disableAndroidSuperclassValidation=true"
androidopts="$androidopts -Dksp.arg.dagger.hilt.internal.useAggregatingRootProcessor=false"
LD_PRELOAD=$java_home/lib/libjsig.so java $androidopts -Dksp.backend=kc -Dkc.lib="$libkc" -Didea.home.path="$out" \
	-cp "$out/runksp-classes$procs:$out/kc-aa.jar:$deps" RunKspKt "$androidsrc" "$out/hilt-android" "$androidlibs" \
	> "$out/hilt-android.txt"
rm -rf "$out/hilt-android/caches" "$out/hilt-android/classes"
diff -ru "$here/test/hilt-android/want" "$out/hilt-android"
echo "hilt-android: ok"
stock hilt-android "$androidsrc" "$androidlibs" "$procs" "$androidopts"

# kotlin-inject's processor with kotlin-inject-anvil's over
# test/inject/src: typealiased qualifiers and function types, assisted and
# function injection, generated components that later rounds merge.
. "$here/inject-jars.sh"
injectlibs=$lib/kotlin-stdlib-${kotlin_version}.jar$(jars "${inject_libs[@]}")
procs=$(jars "${inject_procs[@]}")
rm -rf "$out/inject"
LD_PRELOAD=$java_home/lib/libjsig.so java -Dksp.backend=kc -Dkc.lib="$libkc" -Didea.home.path="$out" \
	-cp "$out/runksp-classes$procs:$out/kc-aa.jar:$deps" RunKspKt "$here/test/inject/src" "$out/inject" "$injectlibs" \
	> "$out/inject.txt"
rm -rf "$out/inject/caches" "$out/inject/classes"
diff -ru "$here/test/inject/want" "$out/inject"
echo "inject: ok"
stock inject "$here/test/inject/src" "$injectlibs" "$procs"

# test/rounds/Rounds.kt over test/rounds/src: the class literals in a Java
# source's annotation that name Kotlin source classes, one of which the
# processor generates in its first round and the second round must find,
# and those in a Java source the second round generates, which name Java
# and Kotlin classes the first round generated in packages of their own
# and the third round must find.
rm -rf "$out/rounds-classes" "$out/rounds"
kotlinc -cp "$lib/kotlin-stdlib-${kotlin_version}.jar:$kspwork/symbol-processing-api.jar" -d "$out/rounds-classes" -jvm-target 17 -nowarn \
	"$here/test/rounds/Rounds.kt"
mkdir -p "$out/rounds-classes/META-INF/services"
echo RoundsProvider > "$out/rounds-classes/META-INF/services/com.google.devtools.ksp.processing.SymbolProcessorProvider"
LD_PRELOAD=$java_home/lib/libjsig.so java -Dksp.backend=kc -Dkc.lib="$libkc" -Didea.home.path="$out" \
	-cp "$out/runksp-classes:$out/rounds-classes:$out/kc-aa.jar:$deps" RunKspKt "$here/test/rounds/src" "$out/rounds" \
	"$lib/kotlin-stdlib-${kotlin_version}.jar" > "$out/rounds.txt"
diff -u "$here/test/rounds/want.txt" "$out/rounds/resources/rounds.txt"
echo "rounds: ok"
if [ "$mode" = stock ]; then
	rm -rf "$out/stock-rounds"
	java -cp "$out/runksp-stock:$out/rounds-classes$stockcp" RunKspKt "$here/test/rounds/src" "$out/stock-rounds" \
		"$lib/kotlin-stdlib-${kotlin_version}.jar" > "$out/stock-rounds.txt"
	diff -u "$here/test/rounds/want.txt" "$out/stock-rounds/resources/rounds.txt"
	echo "rounds: stock KSP ok"
fi

# A run that a processor fails: test/errors/Fail.kt reports an error for
# each class of test/errors/src it is asked to. KSP then checks the
# sources, and must report nothing more for a Java source that names
# Kotlin classes, passes a reference to a method with checked exceptions
# and calls a method whose result has wildcard arguments. Stock KSP 2.3.13
# fails in that check (it lacks an IntelliJ extension point), so it isn't
# run.
rm -rf "$out/errors-classes" "$out/errors"
kotlinc -cp "$lib/kotlin-stdlib-${kotlin_version}.jar:$kspwork/symbol-processing-api.jar" -d "$out/errors-classes" -jvm-target 17 -nowarn \
	"$here/test/errors/Fail.kt"
mkdir -p "$out/errors-classes/META-INF/services"
echo FailProvider > "$out/errors-classes/META-INF/services/com.google.devtools.ksp.processing.SymbolProcessorProvider"
if LD_PRELOAD=$java_home/lib/libjsig.so java -Dksp.backend=kc -Dkc.lib="$libkc" -Didea.home.path="$out" \
	-cp "$out/runksp-classes:$out/errors-classes:$out/kc-aa.jar:$deps" RunKspKt "$here/test/errors/src" "$out/errors" \
	"$lib/kotlin-stdlib-${kotlin_version}.jar" > "$out/errors.txt" 2> "$out/errors.err"; then
	echo "build.sh: test/errors: KSP didn't fail" >&2
	exit 1
fi
{ grep -E '^(e: |KSP exited|Exception|[a-zA-Z.]+(Exception|Error))' "$out/errors.err" || true; } > "$out/errors.got"
diff -u "$here/test/errors/want.txt" "$out/errors.got"
echo "errors: ok"

# test/missing: the members of a library class that names a class missing
# from the class path, in KSP's order of JVM names (test/missing/Missing.kt).
rm -rf "$out/missing-lib" "$out/missing-classes" "$out/missing"
kotlinc -cp "$lib/kotlin-stdlib-${kotlin_version}.jar" -d "$out/missing-lib" -jvm-target 17 -nowarn "$here/test/missing/lib/m/"*.kt
rm "$out/missing-lib/m/Missing.class"
kotlinc -cp "$lib/kotlin-stdlib-${kotlin_version}.jar:$kspwork/symbol-processing-api.jar" -d "$out/missing-classes" -jvm-target 17 -nowarn \
	"$here/test/missing/Missing.kt"
mkdir -p "$out/missing-classes/META-INF/services"
echo MissingProvider > "$out/missing-classes/META-INF/services/com.google.devtools.ksp.processing.SymbolProcessorProvider"
LD_PRELOAD=$java_home/lib/libjsig.so java -Dksp.backend=kc -Dkc.lib="$libkc" -Didea.home.path="$out" \
	-cp "$out/runksp-classes:$out/missing-classes:$out/kc-aa.jar:$deps" RunKspKt "$here/test/missing/src" "$out/missing" \
	"$lib/kotlin-stdlib-${kotlin_version}.jar:$out/missing-lib" > "$out/missing.txt"
diff -u "$here/test/missing/want.txt" "$out/missing/resources/missing.txt"
echo "missing: ok"
if [ "$mode" = stock ]; then
	rm -rf "$out/stock-missing"
	java -cp "$out/runksp-stock:$out/missing-classes$stockcp" RunKspKt "$here/test/missing/src" "$out/stock-missing" \
		"$lib/kotlin-stdlib-${kotlin_version}.jar:$out/missing-lib" > "$out/stock-missing.txt"
	diff -u "$here/test/missing/want.txt" "$out/stock-missing/resources/missing.txt"
	echo "missing: stock KSP ok"
fi

# test/dump/Dump.kt over test/dump/src, on kc and on stock KSP: what
# KSP says about each declaration, and the files in the order KSP lists
# them, which is the order their directories list them in, so the two
# are compared with each other rather than with a recorded want.
if [ "$mode" = stock ]; then
	rm -rf "$out/dump-classes" "$out/dump" "$out/stock-dump"
	kotlinc -cp "$lib/kotlin-stdlib-${kotlin_version}.jar:$out/m2/symbol-processing-api-2.3.13.jar" -d "$out/dump-classes" -jvm-target 17 -nowarn \
		"$here/test/dump/Dump.kt"
	mkdir -p "$out/dump-classes/META-INF/services"
	echo DumpProvider > "$out/dump-classes/META-INF/services/com.google.devtools.ksp.processing.SymbolProcessorProvider"
	LD_PRELOAD=$java_home/lib/libjsig.so java -Dksp.backend=kc -Dkc.lib="$libkc" -Didea.home.path="$out" \
		-cp "$out/runksp-classes:$out/dump-classes:$out/kc-aa.jar:$deps" RunKspKt "$here/test/dump/src" "$out/dump" \
		"$lib/kotlin-stdlib-${kotlin_version}.jar" > "$out/dump.txt"
	java -cp "$out/runksp-stock:$out/dump-classes$stockcp" RunKspKt "$here/test/dump/src" \
		"$out/stock-dump" "$lib/kotlin-stdlib-${kotlin_version}.jar" > "$out/stock-dump.txt"
	diff -u "$out/stock-dump/resources/dump.txt" "$out/dump/resources/dump.txt"
	echo "dump: same as stock KSP ($(wc -l < "$out/dump/resources/dump.txt") lines)"
fi
