# kc vs kotlinc

- Machine: Linux x86_64, 4 CPUs
- go version go1.27.2 linux/amd64
- openjdk version "21.0.13.1" 2026-11-17
- info: kotlinc-jvm 2.5.0 (JRE 21.0.13.1+2-1-24.04.1-Ubuntu)
- kotlinc JVM options: -Xmx8g
- Cooldown before each run (outside timing): 0 s
- kc frontend: psi-compile

## 500 files (202004 lines)

| Command | Wall time | vs `kc -j 1` | CPU time (user+sys) | Peak memory |
|:---|---:|---:|---:|---:|
| `kc -j 1` | 7,170 ± 446 ms | — | 10,376 ms | 935 MB |
| `kc -j 4` | 3,888 ± 88 ms | 1.8x faster | 12,274 ms | 1,015 MB |
| `kotlinc (cold JVM)` | 114,260 ms | 15.9x slower | 298,064 ms | 3,921 MB |

- kotlinc in a warm JVM (median of the last 2 of 4 runs in one JVM): 69005 ms
- Same program output: yes (checksum: 2194537)

### In Gradle

Gradle 8.14.3, rebuilding the compile task (`--rerun-tasks`) in one warm daemon: kotlinc in the warm
Kotlin daemon, and kc through `tools/gradle/use-kc.init.gradle.kts`, on the `kc -serve`
processes the daemon keeps (`KC_JOBS` sets `-j`). Medians of 3 rounds, after 2 left out.

| Compiler | The compile task | vs kotlinc | Whole build |
|:---|---:|---:|---:|
| kotlinc | 73,490 ms | 1.0x | 74,534 ms |
| kc -j 1 | 7,049 ms | 10.4x | 8,113 ms |
| kc -j 4 | 5,218 ms | 14.1x | 6,102 ms |

The compile tasks are timed in the daemon, from the start of each task to its end; the
whole build is the gradle command, with its configuration and the jar tasks.

