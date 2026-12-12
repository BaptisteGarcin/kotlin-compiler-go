# Where kotlinc's time goes: 500 files

- openjdk version "21.0.13.1" 2026-11-17, info: kotlinc-jvm 2.5.0 (JRE 21.0.13.1+2-1-24.04.1-Ubuntu)
- kotlinc warm, profiled: 95207 ms; with `-Xbackend-threads=0`: 69247 ms (profiling slows kotlinc down;
  bench/run.sh measures it without, and the phase times below include it)
- kc -j 1: parse 909.3 ms | index 19.8 ms | check 4,847.2 ms | prefetch 34.1 ms | load 89.3 ms | kmeta 17.9 ms | inline 0.8 ms | codegen 2,064.9 ms | create 23.0 ms | write 4,145.4 ms | meta 370.2 ms
- kc -j 4: parse 363.8 ms | index 30.5 ms | check 2,977.9 ms | prefetch 44.5 ms | load 60.4 ms | kmeta 25.7 ms | inline 0.8 ms | codegen 1,870.6 ms | create 14.9 ms | write 7,135.7 ms | meta 692.1 ms

## kotlinc phases (`-Xdump-perf`)

Median of runs 6-10, 501 files, 202505 lines.

| kotlinc phase | Wall time | Share |
|:---|---:|---:|
| Init | 59 ms | 0% |
| Analyze (parse, resolve, check) | 52,743 ms | 56% |
| FIR to IR | 5,736 ms | 6% |
| IR lowering | 17,238 ms | 18% |
| Bytecode generation | 19,234 ms | 20% |
| **Total** | **95,009 ms** | |

- GC pauses: 3,115 ms per run
- Classpath lookups of Kotlin classes: 414, 45 ms per run

## kotlinc profile (JFR)

150,848 samples

| Phase | Share of samples |
|:---|---:|
| IR lowering | 24.7% |
| Bytecode generation | 20.5% |
| Frontend: body resolution (calls, types, inference) | 20.3% |
| Frontend: checkers (diagnostics) | 18.7% |
| FIR to IR | 6.4% |
| Frontend: lexing and parsing | 4.7% |
| Frontend: building raw FIR | 1.4% |
| Frontend: loading classpath symbols | 1.3% |
| Frontend: declaration resolution | 1.3% |
| Other | 0.5% |
| Frontend: other | 0.2% |

96 distinct lowering classes sampled; the largest:

- (pass infrastructure): 6.8%
- ConstEvaluationLowering: 1.1%
- JvmArgumentNullabilityAssertionsLowering: 0.7%
- JvmInlineClassLowering: 0.6%
- ForLoopsLowering: 0.6%

351 distinct checker classes sampled; the largest:

- (tree traversal): 2.7%
- FirOptInUsageBaseChecker: 1.0%
- FirReifiedChecker: 0.7%
- FirConflictsDeclarationChecker: 0.6%
- FirMissingDependencyClassChecker: 0.6%
