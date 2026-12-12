# kc vs kotlinc on kotlinx-coroutines-core

Kotlin/kotlinx.coroutines 1.11.0's kotlinx-coroutines-core for the JVM: 169 files, 34248 lines (common, concurrent and jvm).
Both compilers build a copy without the one `@BuilderInference` annotation (`channels/Deprecated.kt`) that Kotlin 2.5 rejects.

- Machine: Linux x86_64, 4 CPUs
- go version go1.27.2 linux/amd64
- openjdk version "21.0.13.1" 2026-11-17
- info: kotlinc-jvm 2.5.0 (JRE 21.0.13.1+2-1-24.04.1-Ubuntu)
- kotlinc JVM options: -Xmx8g
- Cooldown before each run (outside timing): 0 s
- kc frontend: psi-compile

| Command | Wall time | vs `kc -j 1` | CPU time (user+sys) | Peak memory |
|:---|---:|---:|---:|---:|
| `kc -j 1` | 828 ± 48 ms | — | 1,243 ms | 146 MB |
| `kc -j 4` | 515 ± 30 ms | 1.6x faster | 1,375 ms | 155 MB |
| `kotlinc (cold JVM)` | 27,424 ± 563 ms | 33.1x slower | 89,751 ms | 1,082 MB |

- kotlinc in a warm JVM (median of the last 5 of 10 runs in one JVM): 6010 ms
- Class files: kc 908, kotlinc 850

## In Gradle

Gradle 8.14.3, rebuilding the compile task (`--rerun-tasks`) in one warm daemon: kotlinc in the warm
Kotlin daemon, and kc through `tools/gradle/use-kc.init.gradle.kts`, on the `kc -serve`
processes the daemon keeps (`KC_JOBS` sets `-j`). Medians of 10 rounds, after 2 left out.

| Compiler | The compile task | vs kotlinc | Whole build |
|:---|---:|---:|---:|
| kotlinc | 7,068 ms | 1.0x | 8,065 ms |
| kc -j 1 | 752 ms | 9.4x | 1,739 ms |
| kc -j 4 | 557 ms | 12.7x | 1,537 ms |

The compile tasks are timed in the daemon, from the start of each task to its end; the
whole build is the gradle command, with its configuration and the jar tasks.
