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
  property's receiver, a typealias where an expression is expected
  (`val b = typealias B = A`, which declares nothing), a
  safe callable reference (`f()?::g`), a `when` entry with a stray comma
  or no arrow, an empty index (`a[i, , j]`), an annotation whose
  use-site target has no colon (`@file A`), a parameter without a
  type and a binary operator with a missing operand (`a +`, `13+~/12`),
  a local destructuring declaration with a broken entry (`val ( = p)`,
  whose name-based entries read unresolved properties of an error),
  a type alias with a dotted name (`typealias java.util.Date`), an `if`
  missing its `)` or its body, and an argument missing its comma
  (`f(1 2)`), each with `kotlinc`'s error. It
  leaves out only
  the statements, or declarations, it still can't lower, and records
  them in `syntax.File.Lost`, which scopes the warnings reported (see
  [unsupported.md](unsupported.md)) and which `kc -features` prints as
  `dropped` lines. Of a statement it leaves out, the expressions in it
  that lower on their own are still checked, as FIR resolves those
  around its error expressions (the `map` of `text.map
  Any?::toString`), but not code that runs only if another part does
  (a loop's body, the right operand of `&&`), nor `x!!`, casts,
  assignments and jumps, which would change what the code after it
  knows. So the type errors around a syntax error are
  reported too, but for those at or after the first syntax error on a
  line it left code out of, which would be about what parsing left
  (`syntax.ErrorLines`). Parsing every file with both would add about 35 ms, 5%, to
  compiling kotlinx-coroutines-core: the parse ends after the class path's
  index, so nothing hides it.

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
