# PSI and analysis

Two public packages give tools such as linters a JVM-free view of Kotlin
code: [`psi`](../psi/doc.go) parses it, and [`analysis`](../analysis/analysis.go)
runs `kc`'s checker on what `psi` parsed and reports what it resolved.

```
.kt text ─▶ psi.Parse ─▶ *psi.Snapshot ─▶ internal/lower ─▶ kc AST + provenance
                                                   ─▶ check (with a Recorder) ─▶ analysis facts
```

## psi

`psi.Parse(path, text)` never fails: syntax errors are diagnostics on the
snapshot, and the tree stays lossless (its leaves' texts concatenate to the
source). The parser and lexer are ports of Kotlin 2.5.0's (checked against
tag v2.5.0), so element kinds, nesting, whitespace and comment placement
match the Kotlin compiler's PSI. The tests compare trees with dumps from stock Kotlin made by
[`tools/psidump`](../tools/psidump/README.md) and committed under
`psi/testdata`, so CI needs no JVM.

- **Nodes** live in one preorder array. IDs run from 1 (the `FILE` node) to
  `NodeCount()`, a parent's ID is lower than its children's, and a node's
  subtree is exactly `[ID, SubtreeEnd)`. A `NodeRef` is a small comparable
  value; the zero `NodeRef` is invalid and every method is safe on it.
- **Kinds** are numbered by `psi/kinds.txt`, which is append-only, so kind
  numbers can be persisted. A kind Kotlin renames is renamed in place and
  keeps its number (`CONTEXT_RECEIVER_LIST` became `CONTEXT_PARAMETER_LIST`
  in Kotlin 2.4); a kind Kotlin drops (`HEADER_KEYWORD`, `IMPL_KEYWORD`)
  stays in the file and is never produced. `go generate ./psi` regenerates
  `kinds_gen.go`; CI runs `go run ./cmd/psi-kinds -check`.
- **Offsets** are UTF-8 byte offsets. A snapshot converts them to UTF-16
  offsets and to 1-based lines and columns. `psi` doesn't normalize line
  endings.
- **Snapshots** are immutable and safe for concurrent use. A `Parser` can
  be reused per worker; snapshots don't keep its buffers.

### Performance

`BenchmarkFrontends` (`internal/lower/bench_test.go`) parses a corpus with
each of the two paths the driver's parser can take: `kc`'s own parser
(`syntax`), and `psi.Parse` followed by lowering (`psi+lower`). It also times
`psi.Parse` alone, both with a new parser per file (`psi`) and with one reused
`psi.Parser` (`psi-reused`). It uses only files both frontends accept.

```sh
go test ./internal/lower -run '^$' -bench Frontends -benchmem -count 6
KC_BENCH_CORPUS=<dir> go test ./internal/lower -run '^$' -bench Frontends -benchmem -count 6
```

Medians of 6 runs, Go 1.27.2, 4-core Intel Xeon (linux/amd64), on
`testdata` (489 of 503 `.kt` files, 0.83 MB) and on kotlinx-coroutines-core
1.11.0 (707 of 711 files, 2.64 MB; `bench/survey.sh` clones it):

| Path | testdata MB/s | testdata MB/op | testdata allocs/op | coroutines MB/s | coroutines MB/op | coroutines allocs/op |
|---|---:|---:|---:|---:|---:|---:|
| `syntax` | 13.6 | 64.7 | 195k | 33.1 | 99.9 | 300k |
| `psi` | 4.1 | 212.6 | 136k | 11.1 | 323.6 | 332k |
| `psi-reused` | 5.8 | 150.2 | 124k | 13.9 | 229.0 | 315k |
| `psi+lower` | 3.0 | 252.8 | 469k | 8.6 | 382.9 | 823k |

- **Lowering costs about what parsing does**, as planned. On coroutines it
  takes 68 ms per pass, against 80 ms for `syntax`; on testdata 70 ms,
  against 61 ms.
- **`psi.Parse` itself is about 3× slower than `kc`'s parser**, and that
  makes the whole psi path 3.8× (coroutines) to 4.5× (testdata) slower.
  The parser builds the full lossless tree, including whitespace, comments
  and every intermediate element. Most of its allocation is the marker list
  (`builder.mark`, 54% of bytes) and the tree under construction
  (`treeWriter.add`, 27%). A reused `Parser` keeps those buffers between
  files and cuts the parse to about 2.4× `syntax`. Runs of the same
  benchmark varied by up to 10%.
- **So `kc` parses a file with `psi` only when its own parser rejects
  it**, to report every syntax error as `kotlinc` does, with those of
  `lower.TreeErrors`: code `kotlinc`'s grammar accepts and its FIR builder
  rejects. The file is then checked as `lower.FileRecovering` lowers that
  tree. It keeps what FIR keeps of broken code: a construct `kotlinc`'s
  grammar accepts and FIR rejects, with that error reported, such as a
  local variable's type parameters; a placeholder of no type for a
  missing argument, selector, callee or loop range; a class where an
  expression is expected, checked as a local class; a function with no
  name or body, a named anonymous function, type arguments with no call,
  a qualifier with type arguments (`C<Int>.Companion`, through which
  members are unresolved and nested classes reported), a selector that
  isn't a name, a catch parameter's default value, a loop variable's or
  a star projection's modifiers, a `when` subject variable without an
  initializer, an object expression's constructor, a local extension
  property's receiver, a local typealias (which declares nothing), a
  safe callable reference (`f()?::g`), a `when` entry with a stray comma
  or no arrow, an empty index (`a[i, , j]`), an annotation whose
  use-site target has no colon (`@file A`), a parameter without a
  type and a binary operator with a missing operand (`a +`, `13+~/12`),
  each with `kotlinc`'s error. It
  leaves out only
  the statements, or declarations, it still can't lower, and records
  them in `syntax.File.Lost`, which scopes the warnings reported (see
  [unsupported.md](unsupported.md)) and which `kc -features` prints as
  `dropped` lines. So the type errors around a syntax error are
  reported too, but for those at or after the first syntax error on a
  line it left code out of, which would be about what parsing left
  (`syntax.ErrorLines`). Parsing every file with both would add about 35 ms, 5%, to
  compiling kotlinx-coroutines-core: the parse ends after the class path's
  index, so nothing hides it.

### One parser

`kc` is to keep only `psi`'s grammar and drop its token parser, on the
condition that the compiler gets no slower. The `psi-compile` benchmark
is the path that is to replace `syntax`: a reused `psi.Parser` in its
compile mode, which builds a tree without trivia and parses blocks where
they occur rather than collapsing and reparsing them (`TestEagerLazySame`
checks that this gives the same tree), lowered without provenance by
`lower.Compiler`. The token parser is
removed only when both gates hold:

- `psi-compile` is no slower than `syntax` in `BenchmarkFrontends`, and
  allocates no more, on testdata and on kotlinx-coroutines-core;
- `kc -j 1` and `kc -j <all CPUs>` compile kotlinx-coroutines-core
  (`bench/coroutines-time.sh`) within 2% of the time they take with the
  token parser.

`bench/frontend.sh` runs both benchmarks on both corpora and compares
`psi-compile` with `syntax` with benchstat; `BenchmarkFrontendStages`
splits the `psi-compile` time into `psi`'s stages and lowering.

The baseline, medians of 6 runs, Go 1.27.2, 4-core Intel Xeon
(linux/amd64), on `testdata` (2.14 MB) and on kotlinx-coroutines-core
1.11.0's main sources (`common`, `concurrent` and `jvm`, 1.47 MB):

| Path | testdata ms/op | testdata MB/op | testdata allocs/op | coroutines ms/op | coroutines MB/op | coroutines allocs/op |
|---|---:|---:|---:|---:|---:|---:|
| `syntax` | 124 | 85 | 483k | 27 | 15 | 99k |
| `psi-compile` | 625 | 315 | 1198k | 130 | 65 | 244k |

| `psi-compile` stage | testdata ms/op | coroutines ms/op |
|---|---:|---:|
| lex | 66 | 20 |
| events (parsing, but for collapsed blocks) | 127 | 28 |
| publish (the tree, and the collapsed blocks' reparse) | 180 | 36 |
| positions | 7 | 3 |
| lowering | 214 | 45 |

Parsed eagerly, the grammar itself takes about 240 ms of testdata's
time and building the tree about 45 ms; trivia is 19% of the nodes. Half
of `psi`'s allocation is the marker list and the tree. `syntax`'s own
lexer (`syntax.Tokenize`) takes about 77 ms of its time, so its parsing
proper takes about 45 ms: that, not the lexer, is what `psi`'s grammar
has to approach.

Progress, on testdata:

- **Lexer.** Words take an ASCII fast path, keywords are found by length
  and first letter rather than hashed, and operators by their first
  byte. The lexer also tags each identifier that spells a soft keyword,
  so the parser matches soft keywords (`at`, `atSet`) by comparing kinds
  rather than text. Lexing went from about 63 to about 32 ms, and
  `psi.Parse` with a reused `Parser` got 14% faster, with the same trees
  (`TestCorpusTrees`, and a differential fuzz against the previous
  lexer).
- **Engine.** Markers hold no pointers (error messages are in a side
  table), so the collector doesn't scan them. A `Parser` keeps its
  builders' slices, presized from the token count, and reuses one builder
  and parser per nesting level for the blocks it reparses. The tree is
  handed to the snapshot rather than copied. `Drop` leaves a tombstone
  rather than moving every later production, and a marker finds its
  start production from where it was added. Binary operators' precedence
  is an array rather than a map, and the parser calls the builder
  directly rather than through an interface where it can. Parsed
  eagerly (`BenchmarkEngine`), the grammar went from about 220 to about
  137 ms and the whole parse from 304 to 212 ms, allocating 72 MB rather
  than 194 MB. Trees are unchanged (as above, with the differential fuzz
  also run on a reused `Parser`).

After the engine work, medians of 6 runs:

| Path | testdata ms/op | testdata MB/op | testdata allocs/op | coroutines ms/op | coroutines MB/op | coroutines allocs/op |
|---|---:|---:|---:|---:|---:|---:|
| `syntax` | 123 | 85 | 483k | 29 | 15 | 99k |
| `psi-compile` | 403 | 193 | 934k | 98 | 36 | 190k |

| `psi-compile` stage | testdata ms/op | coroutines ms/op |
|---|---:|---:|
| lex | 28 | 11 |
| events | 87 | 19 |
| publish | 124 | 23 |
| positions | 6 | 3 |
| lowering | 197 | 38 |

The grammar's profile is now flat: marking, token queries (`at`, `tt`),
writing the tree and lexing each take 5 to 15% of it, with no single
cost left to remove. At about 137 ms for testdata it is three times the
45 ms of `syntax`'s parsing, which is more than the separate tree and
lowering passes leave room for under the strict gate.

- **Engine, second pass.** The builder keeps the current token's type
  in a register, which whatever moves the cursor, remaps a token,
  changes the joining mode or starts a speculative parse clears; the
  parser's `tt`, `at`, `eof`, `advance` and `mark` answer from it in
  code the compiler inlines, `at` for hard keywords and punctuation by a
  table. Where the ported grammar marked, found nothing and rolled back
  or dropped the marker (after every call, for a trailing lambda; before
  every declaration, for modifiers) it now checks first, leaving the
  builder as the mark and rollback would have. Marks fell from 2.07 to
  1.22 per token and rollbacks from 0.42 to 0.09 (`go test -tags
  psistats -run TestEngineStats ./psi` counts them). Markers are 8
  bytes. Bracket nesting is counted while lexing, and whitespace and
  plain punctuation take a fast path in the lexer. Parsed eagerly, the
  grammar went from about 140 to about 77 ms (runs interleaved with the
  previous engine's) and the whole parse from 218 to 156 ms. Trees are
  unchanged (`TestCorpusTrees`, `TestEagerLazySame`, and the
  differential fuzz against the previous engine, lazy and eager, fresh
  and reused `Parser`).

After the second engine pass, medians of 6 runs:

| Path | testdata ms/op | testdata MB/op | testdata allocs/op | coroutines ms/op | coroutines MB/op | coroutines allocs/op |
|---|---:|---:|---:|---:|---:|---:|
| `syntax` | 121 | 85 | 483k | 27 | 15 | 99k |
| `psi-compile` | 354 | 193 | 945k | 85 | 36 | 193k |

| `psi-compile` stage | testdata ms/op | coroutines ms/op |
|---|---:|---:|
| lex | 25 | 11 |
| events | 52 | 12 |
| publish | 82 | 17 |
| positions | 6 | 3 |
| lowering | 187 | 38 |

Eager parsing of testdata now takes about 25 ms to lex, 77 ms for the
grammar and 45 ms for the full tree. What is left of the grammar's time
is spread over the ported grammar's own functions and the builder calls
they make, with no single site above 10%.

- **Compile mode.** `Parser.ParseOptions` with `psimode.Options{Compile:
  true}` (`internal/psimode`, so the mode stays out of `psi`'s API)
  parses blocks eagerly and builds a tree with full mode's node ranges
  but no whitespace or comment leaves and no UTF-16 checkpoints
  (`TestCompileTree` checks it is the eager full tree without its
  trivia). `lower.Compile` lowers it without provenance; lowering finds
  line breaks and glued literals from the source between nodes rather
  than from trivia leaves, reuses the snapshot's line table with a hint
  for the line it found last, and carves child lists from a per-file
  arena (`TestCompileSame` and `FuzzCompileSame` check that `Compile` of
  the compile tree gives `File`'s AST of the full tree, positions and
  errors included). Parsing testdata in compile mode takes about 142 ms
  against 153 ms eager, and lowering it about 122 ms against 187 ms.

After compile mode, medians of 6 runs (the testdata runs were noisy;
interleaved runs on a quiet machine give 275 ms against 108 ms):

| Path | testdata ms/op | testdata MB/op | testdata allocs/op | coroutines ms/op | coroutines MB/op | coroutines allocs/op |
|---|---:|---:|---:|---:|---:|---:|
| `syntax` | 130 | 85 | 483k | 26 | 15 | 99k |
| `psi-compile` | 322 | 178 | 605k | 67 | 30 | 126k |

| `psi-compile` stage (testdata from the interleaved runs) | testdata ms/op | coroutines ms/op |
|---|---:|---:|
| lex | 25 | 11 |
| events | 74 | 16 |
| publish | 44 | 9 |
| positions | 6 | 3 |
| lowering | 122 | 24 |

Compiling kotlinx-coroutines-core with `kc` (medians of 10 runs, two
rounds each), parsing with `psi-compile` (compile mode and `Compile`,
the full parse for files with syntax errors) rather than `syntax`
changes the `parse` phase from 55 to 95 ms at `-j 1` and from 34 to 62
ms at `-j 4`, about 6% of the wall time at both; the class files are
identical. The end-to-end gate allows 2%, so the separate tree and
lowering passes still cost too much: what is left of lowering is
building the AST and walking a tree twice the size of `syntax`'s
allocations, with no single site above 10%.

- **Events.** `Parser.ParseEvents` parses as compile mode does but
  writes the tree as a post-order list of leaves and node ends
  (`psimode.Events`) rather than building a `Snapshot`: no node ranges,
  no whitespace balancing, and slices reused between files
  (`TestFusedEvents` checks it against the compile tree). It is the input
  of a lowering that is to build the AST bottom-up, from each node's
  children's values, without walking a tree. Parsing alone, it takes
  27.5 ms for coroutines against compile mode's 42 ms (lex 11, grammar
  13, writing the events 3.5), and 98 ms for testdata against 178 ms,
  allocating 0.6 and 2.4 MB rather than 11 and 76 MB.

- **Compact tree.** `internal/lower` lowers from its own tree (`tree.go`)
  rather than psi's: psi's nodes without trivia, with each node's
  children adjacent in one array (listing them is free), preorder IDs as
  psi's but counting no trivia, and token indices, so a position is one
  lookup. Full mode builds it from a snapshot in one pass in ID order
  (`Snapshot.Raw`), keeping psi's ranges and node IDs for provenance;
  `lower.Compiler` builds it straight from `ParseEvents`, with no
  snapshot, and lowers it without provenance, reusing its buffers
  between files (`ok` is false for a file with syntax errors, which the
  caller parses in full). There is still one lowering. A differential
  harness against the lowering before it (`File`, `FileRecovering`,
  `Signatures`, `TreeErrors` and provenance on testdata, `testdata/errors`
  and `psi/testdata/src`, and a fuzz run) found no difference, and
  `TestCompileSame` and `FuzzCompileSame` check `Compiler` against
  `File`. Full mode (`psi+lower`) is about 3% slower than before, for
  building the tree.

  On a quiet machine, `psi-compile` now takes about 220 ms for testdata
  (`syntax` 113) and 55 ms for coroutines (`syntax` 27), allocating 85
  and 16 MB (562k and 121k allocations; `syntax` 85 and 15 MB, 483k and
  99k). Coroutines' stages: lex 11, events 15, writing them 3.7, the
  tree 6.2, lowering 19.5 ms. For `kc` on kotlinx-coroutines-core
  (medians of 10 runs, two rounds), the `parse` phase is still about 43
  ms longer than `syntax`'s at `-j 1` (66 against 109 ms) and 25 ms at
  `-j 4`, 5 to 6% of the wall time against a 2% budget; the class files
  are identical. psi's parse alone (lex and grammar, 26 ms for
  coroutines) now takes as long as `syntax`'s whole parse into the AST,
  so no lowering can meet the gates: they need a faster grammar engine.

- **Engine work.** Measured with instruction counts (cachegrind, with
  `GODEBUG=asyncpreemptoff=1`) as well as time, since this machine's
  timings vary by 30%. The lexer lexes identifiers, whitespace and
  single-character operators without `next`'s dispatch and finds comment
  ends with `IndexByte`; the event writer skips dropped markers rather
  than compacting the production list. `ParseEvents` now writes the
  compact tree lowering walks (`psimode.Events`: post-order nodes with
  their children's indices adjacent, parents, sizes and token spans), so
  lowering only numbers it in preorder: writing events and building the
  tree go from 9.7 to 7.7 ms on coroutines and from 41 to 34 ms on
  testdata. Precomputing each token's trivia run and newline (so that
  the builder skips whitespace in one step) cut instructions but not
  time, and was dropped.

  After this engine work, `BenchmarkFrontends` (minima of 5 runs) gives
  `psi-compile` 50 ms for coroutines against `syntax`'s 28 (stages: lex
  6, grammar 14.5, writing the tree 5.4, numbering it 2.5, lowering 20)
  and 209 ms for testdata against 115, about 1.8 times. For `kc` on
  kotlinx-coroutines-core (medians of 10 runs, two rounds), the `parse`
  phase is about 37 ms longer than `syntax`'s at `-j 1` (was 43) and 12
  to 26 ms at `-j 4`, 4 to 5% of the wall time against a 2% budget; the
  class files are identical. Lowering is now the largest stage, and the
  grammar's cost is spread over the builder's primitives with no site
  above 2% of its instructions.

- **Block comments.** The lexer skips a block comment's text up to the
  next `/` or `*` in one loop rather than one character per call of
  `next`: lexing coroutines, about half comments, goes from 12.7 to 6.8
  ms (testdata, with few comments, is unchanged at about 26 ms).

- **Bottom-up lowering.** `Parser.ParseInto` gives the compile tree to
  a `psimode.Sink` node by node, in post-order, as it is written, and
  `lower.Compiler` lowers it as it comes (`internal/lower/bottomup.go`
  and `bu_*.go`): each node's action builds its AST from its children's
  values, on a stack. A node whose lowering depends on where it is (a
  declaration, a type, a parameter list, modifiers) keeps its children
  for the node around it, which lowers them with a port of the top-down
  code. Annotations that psi puts on a statement's leftmost operand wait
  until it is known whether a statement takes them; anonymous functions
  are numbered in source order at the end. Whatever the bottom-up
  lowering doesn't cover, and every error the top-down lowering would
  report, declines: the parse is then written as events
  (`Parser.WriteEvents`, without parsing again) and lowered top-down, so
  the result is the same by construction. `TestCompileSame` and
  `FuzzCompileSame` check `Compiler` against `File`, and
  `FuzzBottomUpSame` mutates the test files and checks the bottom-up
  lowering against the top-down one on the same tree (1.8M inputs, no
  difference). No file of kotlinx-coroutines-core declines; 28 of the
  1634 test files do, all but 8 with errors.

  It gains less than projected: the sink costs about what writing the
  tree did (5.5 ms for coroutines), and the actions about 15 ms, most of
  it building the AST, so of the tree's 8 ms and the navigation's 4 ms,
  little is left once deferred children are copied and the stack is
  kept. Entries hold no pointers (values are in a side table), so the
  stack and the chunks of deferred children, kept between files, take no
  write barriers and no GC scanning. `BenchmarkFrontends` (minima of 4
  to 5 alternating runs, on a machine whose timings vary by 10%) gives
  `psi-compile` 42 to 49 ms for coroutines against `syntax`'s 25 to 29
  and the top-down path's (`psi-topdown`) 45 to 50, and 199 to 237 ms
  for testdata against 113 to 119 and 206 to 235: 1.7 and 2 times
  `syntax`, with 113k and 507k allocations against 99k and 483k. G1 is
  out of reach: psi's lexer and grammar alone take about as long as
  `syntax`'s whole parse.

  For `kc` on kotlinx-coroutines-core (`Compiler` in the driver, medians
  of 10 runs, two rounds), the wall time is the same as with `syntax`
  within the noise (707 and 706 ms, 726 and 732 ms at `-j 1`; 482 and
  466, 492 and 496 ms at `-j 4`), but the `parse` phase is 14 to 20 ms
  longer at `-j 1` (65 against 79 to 86 ms) and 16 to 21 ms at `-j 4`
  (36 against 52 to 57 ms): 2 to 4% of the wall time, at or above the
  2% budget. The class files are identical.

- **Engine work, part 2.** Four changes to the engine, each kept only if
  it lowered both instructions and time, with the trees, diagnostics and
  tokens checked against the engine before them on the three corpora
  and by fuzzing:
  - Sub-parsers (for an extension receiver and a `by` clause), the
    receiver patterns and the lexer's stack are reused rather than
    allocated: 384 allocations per pass over coroutines rather than
    9,294 (2.6k rather than 40k for testdata).
  - Switching the joining of complex tokens forgets the current token
    only when it could read differently, `parseTypeRefContents` reads its
    lookaheads only at `context` or `dynamic`, and `atHard` tests hard
    keywords without the soft-keyword check: slow token reads fall from
    0.32 to 0.23 per token.
  - Checkpoints (`builder.checkpoint`, `markAt`) stand for the markers
    that are mostly dropped: the heads of binary and postfix
    expressions, type references, `errorIf` and receiver annotations.
    A marker is made only when the node is: marks fall from 1.22 to 0.91
    per token and drops from 0.47 to 0.08 (testdata).
  - The lexer lexes words, whitespace and operators outside strings in a
    loop that keeps its position in a local, including the operators
    that start longer ones, which went through all of `lexMain`'s rules.

  `BenchmarkEngine/events` (minima of 6 alternating runs) now takes 20.9
  ms for coroutines rather than 23.0 (lex 5.5 to 4.3, grammar 12.7 to
  11.6, writing 4.9) and 88 ms for testdata rather than 103 (lex 21.5 to
  16, grammar 58 to 50, writing 23 to 22). Two changes cut instructions
  but not time and were dropped: writing soft keywords by index into a
  cleared buffer, and skipping indentation eight bytes at a time (most
  whitespace tokens are one space).

  `BenchmarkFrontends` (minima of 5 alternating runs) gives
  `psi-compile` 44 ms for coroutines rather than 48 (`syntax` 27.5) and
  208 ms for testdata rather than 212 (`syntax` 126 to 129): 1.6 times
  `syntax`, with 104k and 470k allocations against 99k and 483k. psi's
  instructions fall by 11%, but the lowering's are the same, and the
  runtime (allocation and GC, for an AST of about the size `syntax`
  builds) is 40% of the frontend's instructions. For `kc` on
  kotlinx-coroutines-core at `-j 1` (40 runs, alternating `syntax` and
  `psi-compile` before and after), the `parse` phase takes 89 ms against
  93 before and `syntax`'s 68, and the wall time 748 ms against 718: 3 to
  4%, over the 2% budget. At `-j 4`, where parsing overlaps indexing,
  the wall times are the same within the noise (519 against 533 ms). The
  class files are identical. G1 remains out of reach, and G2 holds at
  `-j 4` but not at `-j 1`. Of `psi-compile`'s 44 ms for coroutines,
  the engine takes 21 and the lowering, building the AST, 23, about
  what `syntax`'s whole parse takes: closing the gap needs the AST built
  with fewer allocations as much as a faster engine.

## analysis

`analysis.AnalyzeArena(ctx, cfg, snapshots)` analyzes the snapshots as one
module:

1. Each snapshot is lowered to `kc`'s AST by `internal/lower`, directly
   from the tree, with a provenance table from AST node to psi node. The
   lowering produces the same AST as `kc`'s own parser; a differential test
   compares them on every `testdata/**/*.kt`, and CI runs the whole test
   suite with `KC_FRONTEND=psi`.
2. The library (JDK, class path) is opened as `kc` opens it, and the files
   are checked by `check.CheckContext`, which honors cancellation. A
   `check.Recorder` reports what the AST doesn't keep: when coverage,
   whether a statement's value is used, unreachable statements.
3. The checked AST is walked back to psi nodes, and facts are exported
   keyed by `ElementID{Snapshot, Node}`.

Code that `kc` can't compile is reported as diagnostics (`source_error`,
or `unsupported:<feature>` for constructs `kc` doesn't support). Errors the
checker finds in otherwise supported code don't stop the facts: like
kotlinc, it resolves what it can, and the facts are of what it resolved.
A name the checker reports as unresolved (`UNRESOLVED_REFERENCE`), the
call whose callee it is and the qualified expression it ends are
`Unresolved`, with an `Error` type. A variable of an unresolved type, and
each reference to it, keeps its symbol and has an `Error` type. Another
expression of no type has no type.
A missing fact is then unknown, not absent. Syntax errors, unsupported
constructs and duplicate facade classes stop analysis before checking, with
no facts at all. Scripts (`.kts`) return `ErrUnsupported`.

`Data.Capabilities` lists the fact families that are computed; a fact field
of a family outside it is always zero, and a caller that needs it should
refuse to run rather than read zeros. `Result`'s methods return deep copies.
