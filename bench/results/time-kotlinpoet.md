# kc vs kotlinc on kotlinpoet

square/kotlinpoet 2.4.0's JVM library: 39 files, 8696 lines (commonMain and jvmMain).

- Machine: Linux x86_64, 4 CPUs
- go version go1.27.2 linux/amd64
- openjdk version "21.0.13.1" 2026-11-17
- info: kotlinc-jvm 2.5.0 (JRE 21.0.13.1+2-1-24.04.1-Ubuntu)
- kotlinc JVM options: -Xmx8g
- Cooldown before each run (outside timing): 0 s
- kc frontend: psi-compile

| Command | Wall time | vs `kc -j 1` | CPU time (user+sys) | Peak memory |
|:---|---:|---:|---:|---:|
| `kc -j 1` | 406 ± 39 ms | — | 658 ms | 105 MB |
| `kc -j 4` | 279 ± 21 ms | 1.5x faster | 717 ms | 109 MB |
| `kotlinc (cold JVM)` | 17,111 ± 659 ms | 42.1x slower | 53,153 ms | 980 MB |

- kotlinc in a warm JVM (median of the last 5 of 10 runs in one JVM): 3171 ms
- Class files: kc 113, kotlinc 120

## In Gradle

Gradle 8.14.3, rebuilding the compile task (`--rerun-tasks`) in one warm daemon: kotlinc in the warm
Kotlin daemon, and kc through `tools/gradle/use-kc.init.gradle.kts`, on the `kc -serve`
processes the daemon keeps (`KC_JOBS` sets `-j`). Medians of 10 rounds, after 2 left out.

| Compiler | The compile task | vs kotlinc | Whole build |
|:---|---:|---:|---:|
| kotlinc | 3,778 ms | 1.0x | 4,626 ms |
| kc -j 1 | 318 ms | 11.9x | 1,243 ms |
| kc -j 4 | 216 ms | 17.5x | 1,144 ms |

The compile tasks are timed in the daemon, from the start of each task to its end; the
whole build is the gradle command, with its configuration and the jar tasks.
