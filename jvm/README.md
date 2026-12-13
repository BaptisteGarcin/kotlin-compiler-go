# JVM side of kc's Analysis API

This directory holds the JVM half of kc's implementation of the Kotlin
Analysis API (AA) 2.5.0. Its first client is KSP2. See
[docs/analysis-api.md](../docs/analysis-api.md) for the design and progress.

| Directory | What |
|---|---|
| `aa-api/` | `build.sh` builds the AA 2.5.0 public API jar from the Kotlin sources at tag `v2.5.0`, compiled against `org.jetbrains.kotlin:kotlin-compiler:2.5.0` from Maven Central; its `VERSION` is the one place this directory and detekt's fork read the Kotlin version of the Analysis API jar and its libraries from |
| `libkc/` | the JVM side of the JNI bridge to `cmd/libkc` (`KcBridge` in Java, as it must name no class outside the JDK, and the rest in Kotlin; `compile.sh` compiles it), its stress test and its test in several class loaders; `build.sh` builds the library for the host, `natives.sh` packs it into a natives jar |
| `ksp/` | `build.sh` checks out kc's fork of KSP2 (google/ksp's main, past release 2.3.13, and kc's commits, on branch [`kc-backend` of barteo/ksp](https://github.com/barteo/ksp/tree/kc-backend)) and compiles the `kotlin-analysis-api` module against the `aa-api` jar |
| `detekt/` | detekt (its main) on kc, which lives in detekt's fork ([`barteo/detekt`, branch `kc-tooling`](https://github.com/barteo/detekt/tree/kc-tooling/kc)): `build.sh` checks out the fork at the commit it pins and runs its `kc/build.sh` against this checkout of kc; `build.sh test` checks the findings on the fork's fixtures, in CI ([docs/detekt.md](../docs/detekt.md)) |
| `kc-aa/` | the `kc` KSP backend: the Analysis API answered by kc through `libkc`; `build.sh test` runs KSP's processing loop on it over the slice, Moshi and Dagger projects; `build.sh stock` also runs them on stock KSP; both run in CI (`.github/workflows/analysis-api.yml`); `loader/` is the class KSP's Gradle plugin calls, which keeps kc's class path apart from the processors'; `gradle.sh` runs the KSP tasks of Gradle builds on kc in one daemon and compares their output with stock KSP's |
| `publish/` | kc's Maven artifacts: `kc-aa/package.sh` lays out their files, `gradle -p publish` gives them coordinates, POMs and signatures (`publishToMavenLocal`, or `publishAllPublicationsToStagingRepository` for `central.sh`); `publish/smoke` is a Gradle build that depends on them by their coordinates (see below) |

## Maven artifacts

kc's Analysis API is published as Maven artifacts, group `io.github.barteo.kc`,
version the kc release's (`2.5.0-1`):

| Artifact | What |
|---|---|
| `kc-aa` | the Analysis API answered by kc: `KcStandalone`, `KcModuleConfig`, the KSP backend, and the JNI bridge's JVM side |
| `kc-aa-api` | the Analysis API 2.5.0 that `kc-aa` implements, built by `aa-api/` |
| `libkc:<version>:natives-<os>-<arch>` | libkc for one platform: `linux`, `macos` or `windows`, `x86_64` or `aarch64` |

```kotlin
dependencies {
    implementation("io.github.barteo.kc:kc-aa:2.5.0-1")
    runtimeOnly("io.github.barteo.kc:libkc:2.5.0-1:natives-linux-x86_64")
}
```

`kc-aa` finds libkc in the natives jar on its class path, so nothing needs
`-Dkc.lib` or `LD_PRELOAD`. [docs/analysis-api.md](../docs/analysis-api.md#published-artifacts)
has the details. To try them locally:

```
jvm/kc-aa/package.sh                    # build/publish: the jars, the host's natives
gradle -p jvm/publish publishToMavenLocal
gradle -p jvm/publish/smoke run         # KcStandalone over jvm/publish/smoke/fixture
gradle -p jvm/publish/smoke daemon      # the same, three times in the Gradle daemon
```
