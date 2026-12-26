# Design

```
.kt files   ─(parallel)─▶ lex + parse ─▶ declare names ─▶ resolve imports
            ─▶ resolve supertypes ─▶ resolve signatures
            ─▶ infer omitted types (sequential) ─(parallel)─▶ check bodies
            ─(parallel)─▶ generate + write .class files
.java files ─▶ read declarations (bodies skipped)
JDK, -cp    ─(concurrently with parsing)─▶ index class names
            ─(concurrently with parsing)─▶ read the default imports' metadata
            ─(on first use, during checking)─▶ read and parse class files
            ─(on first call, during checking)─▶ analyze inline functions' bodies
```

| Package | Role |
|---|---|
| `internal/syntax` | Lexer (newline-aware, as Kotlin's grammar requires), AST, recursive-descent parser |
| `internal/types` | Types and symbols, independent of the AST |
| `internal/check` | Name resolution, type checking and inference, smart casts; annotates the AST |
| `internal/classfile` | Constant pool, bytecode assembler with stack tracking and frames, class file reader and writer, instruction decoder |
| `internal/classpath` | Reads the JDK's module image (`lib/modules`), jars and class directories |
| `internal/javasrc` | Reads the declarations of a mixed module's Java sources |
| `internal/kmeta` | Decodes and encodes Kotlin metadata: `@kotlin.Metadata`, `.kotlin_module`, `.kotlin_builtins` |
| `internal/inline` | Analyzes the bytecode of library inline functions for the inliner |
| `internal/codegen` | AST to bytecode, including the inliner and the compiler plugins' code |
| `internal/driver` | Pipeline and worker pools |
| `psi` | Public lossless parser with the Kotlin compiler's PSI shape (see [PSI and analysis](psi.md)) |
| `internal/lower` | Lowers a psi tree to the AST `internal/syntax` builds, with provenance |
| `analysis` | Public API: checks psi snapshots and reports facts keyed by psi node |

The front end is `internal/syntax`'s parser by default. With
`Options.Frontend` (or `KC_FRONTEND`) set to `psi`, files are parsed by
`psi` and lowered by `internal/lower` instead; both give the same AST, and
CI runs the test suite through each. The shared desugarings (delegated
properties, callable references, modifiers) are in
`internal/syntax/build.go`.

Omitted return and property types are inferred first, in order, because
other files' bodies depend on them; after that the parallel phases only
read shared symbols. The class files follow `kotlinc`'s ABI; where they
differ is listed in [Unsupported Kotlin](unsupported.md#differences-from-kotlinc).

## Inputs

**Class path.** `internal/classpath` indexes class names at startup: the
JDK's `lib/modules` image (about 28,000 classes), then each `-cp` entry,
earlier entries winning. Indexing reads only the image's tables and the
jars' central directories, takes about 5 ms, and runs while the sources
are parsed. A class file is parsed when the checker first needs the
class, and then only its supertypes and member signatures.

The class paths of a process share the jars and JDK images they list,
and the classes read from them (`internal/classpath/store.go`): a
language server opens a class path per module, and most modules list the
same jars. A file is keyed by its path, size and modification time, so a
rebuilt jar is a new file. A file no class path uses is kept for the next
one that lists it, up to a number of files and for a while
(`classpath.Retention`, `analysis.SetFileRetention`). Directories of
classes, which builds change, aren't shared.

**Java** declarations are seen as Kotlin sees them: primitives and boxes
map to `Int` and `Int?`, reference types are platform types (`String!`),
wildcards are projections, and `getX()`/`setX(v)` are properties. For a
mixed module, `.java` files on the command line are read by
`internal/javasrc`, declarations only, into the `classfile.Info` a class
file would give; `javac` compiles them later against `kc`'s output.

**Kotlin metadata.** With `kotlin-stdlib.jar` on the class path, Kotlin
declarations come from metadata, decoded by `internal/kmeta`'s small
protobuf reader: `@kotlin.Metadata` on class files,
`META-INF/*.kotlin_module` (which classes hold each package's top-level
declarations) and `.kotlin_builtins` (classes with no class files, such
as `kotlin.Int` and `List`). The collection types are the `java.util`
interfaces with members from `.kotlin_builtins`; read-only types leave
out the mutating ones.

Packages are read lazily: the first lookup in one reads its classes in
parallel, decoding only names, and a declaration is decoded when its name
is first used. The default imports (`defaultPackages`: `kotlin`,
`kotlin.collections`, `kotlin.text` and six more) are read ahead by a
goroutine once the class path is indexed, while sources are still
parsed; checking waits only for a package not read yet (`prefetch` in
`-time`). Lookups are cached per file, class members in a shared table,
and type argument lists are interned.

## Checking

**Passes.** Before bodies are checked in parallel, passes run over all
files in order:

1. Declare classes, top-level functions, properties and typealiases.
2. Resolve imports, then typealiases' right sides.
3. Resolve supertypes. This must precede any subtype check: `asSuper`
   caches results in a table shared by all files, so an early check would
   cache `false` for a supertype not yet known.
4. Find hierarchy cycles, record sealed subclasses, resolve signatures,
   give overrides their inherited default values, declare the members
   class delegation implements, and infer omitted types.

The program's classes get the same symbols as the class path's
(`types.ClassSym`), so the checker treats them alike. Member lookup walks
supertypes, superclasses first; an override hides what it overrides by
erased parameters, or for generic supertypes by substituted signature.

**Name resolution** follows Kotlin's tower of implicit receivers: members
of `this`, extensions that fit it, members of companions and objects in
scope, then top-level declarations, with explicit imports before the
package, star imports and default imports. A receiver whose functions
don't take the arguments gives way to the next. Among candidates the most
specific wins; ties prefer non-varargs, then fewer defaults, and
candidates differing only in a lambda's result type are chosen by the
body's type (`@OverloadResolutionByLambdaReturnType`). Typealiases
(`types.AliasSym`) live next to classes in their scope, and uses are
expanded, so the rest of the compiler sees only expanded types.

**Types.** `types.Type` is a small value comparable with `==`: a class
type's arguments are an interned list, and a type parameter points to its
symbol through the same field. `T & Any` is `T` with the flag `D`.

A member access needs the substitution of its receiver's type, a map
from the class's type parameters to the type's arguments (`classSubst`).
While a file's bodies are checked, its checker keeps those it has made,
by class and argument list (`Checker.substs`, at most 512), since code
names the same types again and again: 9,409 of a compile of
kotlinx-coroutines-core's 16,333 are found there. It keeps only a
substitution that is the arguments and nothing else, not one of a raw
type or with a star for an `out` parameter, which has the parameter's
bound. No caller changes a substitution it is given.

**Inference.** Each generic call gets a constraint system
(`internal/check/infer.go`) with one variable per type parameter.
Arguments add `argument <: parameter`, reduced to bounds through generic
supertypes and variance; a variable is fixed to the common supertype of
its lower bounds, or else its most specific upper bound. A generic call
that is an argument of another joins the outer system, as in K2, and so
do the branches of an `if` or `when` used as a value. A lambda argument
is checked after the other arguments, once the variables in its parameter
types are fixed, and its body constrains the result. Builder inference
(`buildList { add("x") }`) checks a lambda once, with the builder's
variables open (`stubInference`), following K2's partially constrained
lambda analysis (`internal/check/pcla.go`): the calls in the lambda that
mention the variables are postponed and join the builder's constraint
system, shared with the builders around and in it, and a variable is
fixed on demand where a member of a value of its type is needed. When
the variables are inferred the check is kept (`pclaCommit`): a writer
(`pclawrite.go`) substitutes the inferred types into the lambda's tree
and the symbols declared in it, the postponed calls are completed and
their fixups run again, and what the check decided from a type with a
variable is decided again (`pclaDefer`). A nested builder whose
variables depend on those of one around it leaves its lambda to that
one's completion. There is no second check: a lambda that the commit
can't finish is an internal error. `KC_PCLA_DEBUG=1` logs the checks
and `KC_PCLA_STATS=file` lists how each ended.

**Smart casts.** Stable values (`val`s, `this`, final `val` properties
with fields, and local `var`s no closure assigns) are narrowed by `is`
and null checks, `as`, `!!`, `&&`/`||`, early returns, `when` branches
and guards, and the standard library's contracts. A `var`'s narrowing
follows the flow (`internal/check/flow.go`): assignments narrow, branches
join, and loops and `try`s drop what they assign. A value smart-cast to
an unrelated type is of both, an intersection, `Box<T> & Named`
(`narrowedIntersection`), or for the types `kc` doesn't intersect has both
types' members (`castView`). The checker marks
where a cast changes a value's class, and codegen casts there.

**Lambdas and references.** An expected function type gives a lambda its
parameter types. Lambdas for Java SAM interfaces and fun interfaces are
converted. Lambdas and local functions are checked in capture frames on a
stack, which record what they capture; a local function call passes the
callee's captures along, propagated to a fixed point. A callable
reference is parsed as a lambda with an empty body, which the checker
fills in once it knows the parameter types (`::f` is `{ p0 -> f(p0) }`),
so overloads, inference, defaults, SAM conversion and inlining treat it
as a lambda. Codegen then gives it its own `FunctionReferenceImpl` or
`PropertyReference1Impl` class, as `kotlinc` does, whatever its expected
type, so that references to the same function or property are equal. It
names the class written before `::`, or for a function `kc` builds in,
the library's (`LibFun`). `::f` of a member of `this` or of an implicit
receiver is bound to it, as `this::f`. A reference to a suspend function
whose `invoke` may be a state machine is generated as a suspend lambda
converted to a fun interface is (`suspendSAM`).

**Operators** on numbers, `Char`, `Boolean` and `String` are JVM
instructions; otherwise the checker builds Kotlin's call (`a.plus(b)`) as
a `Call` marked `Operator`. Compound assignments and `++` are rewritten
into statements that evaluate receivers and indexes once.

**Multiplatform and contracts.** Code compiles for the JVM only: with
`-Xmulti-platform` or `-Xfragments`, as with `kotlinc` (without it, the
`expect` and `actual` modifiers are errors), a module's fragments compile
together: actual declarations are ordinary ones, expect declarations
without an actual one stand for themselves in the checks and are left out
of code generation, and the two are matched by kind, name and shape, as
K2 matches them (`expectmatch.go`). The files of each common fragment are
checked again on their own, seeing the expect declarations and not the
platform's actual ones, and that check's diagnostics are theirs
(`driver/fragment.go`).
Contracts (`contracts.go`), those of Kotlin 2.3 included (on property
accessors, `holdsIn`, `condition implies returns...`, erased type
checks, some operators), are read from source and metadata, checked,
and written to metadata, with the conditions `kotlinc`'s
`ConeEffectExtractor` reads: `a and b`, `a or b`, `a.not()`, and `a as
T` as `a is T`. The effects of operators' contracts apply at `a + b`, `a
< b`, `a[i]` and `a[i] = v`, which `kotlinc` reports as
`CONTRACT_NOT_ALLOWED` (KT-77175) but applies all the same. A
disjunction a contract implies, `returns() implies (b1 || b2)`,
smart-casts to what its alternatives have in common (their types'
common supertype), and is written as `or_argument`s, never mixed with
`and_argument`s in one expression, as `kotlinc`'s serializer writes
them. A call whose `returnsNotNull()` implies conditions that hold, or a
local `val` it initializes, is not null for `cond implies
returnsNotNull()`.

## Class files

Class files are version 52 (Java 8), and those of a higher
`-jvm-target` say a higher version: the driver raises it as it
writes them (`classfile.SetMajor`), as nothing in them needs it but
string concatenation through `invokedynamic` from Java 9 on and a sealed
class's `PermittedSubclasses` attribute from Java 17 on, which codegen
writes for the target (`Options.JVMTarget`). The assembler
(`internal/classfile/code.go`) computes `StackMapTable` frames in the
same pass that emits code:

- It tracks each stack value's verification type and which locals hold
  values. Each local has a declared type, and slots are never reused, so
  merging paths never needs the class hierarchy.
- A label takes the state of the first edge reaching it and merges later
  ones; where branches leave different reference types (`if`, `when`,
  `?:` as values), codegen gives it the expression's static type.
- Backward jumps are checked against the recorded frame, so a mismatch is
  a compile error rather than a `VerifyError`.
- A handler's frame has the locals assigned when its `try` began, which is
  sound because slots aren't reused. A `try` used as a value first spills
  the stack to locals, as inlined code does (see Inlining).

A file's classes are serialized once all of them are generated, each
once: a class that the file's outputs list twice, as that of an object in
an inline function, gets the bytes of its first entry. A method's frames
are written as they are made (`Code.eachFrame`), with no list of them in
between, and its locals and operand stack start in one block sized by
its parameters.

### The constant pool

Code generation asks a class's pool (`classfile.Pool`) for constants by
their strings, 222,781 times in a compile of kotlinx-coroutines-core for
70,627 constants in 903 class files. Constants are numbered in the order
they are first asked for, so the lookups decide nothing about the
output, only how long it takes:

- The tables that find a constant are kept and used again
  (`poolTab`, from a `sync.Pool`): one from a string's hash to its Utf8
  constant, and three from numbers, for Integer and Float, NameAndType,
  and member references. A pool has them from its first constant until
  `Bytes` writes the class, and the next class gets them emptied. They
  start small and a class with many constants grows them; a table that
  grew large is dropped for a small one, so that an average class
  doesn't clear it.
- Half of the lookups are for a string that was asked for before as
  the same string, not only an equal one: a symbol's name, a literal of
  the compiler's, a class's descriptor, which `types.Desc` makes once
  per class (`ClassSym.descriptor`). A small cache by a string's address
  and length finds those without hashing or comparing the string. It
  holds the address, so the string stays where it is.
- A string that is ASCII without NUL is its own modified UTF-8 and is
  copied to the pool. One scan of the string, eight bytes at a time,
  finds that, and whether it has a `$` or `>.`: only such a constant can
  name a nested class, so only those are read for the `InnerClasses`
  attribute.
- A written pool is its bytes in the class file. A multifile facade
  reads a part's `ConstantValue` constants from them, and a class that
  gets more constants after `Bytes` reads its tables back from them
  (the strings that aren't valid UTF-8, which the bytes don't give
  back, are kept aside).

### Writing

Code generation hands each class to a few writer goroutines
(`driver.classWriter`). On a disk, creating a file can cost far more
than writing it: about 150 µs against 4 µs on ext4 in a directory that
was just deleted and made again, which is what a Gradle task does to its
output directory, and more when several writers create at once. At
`-j 1`, code generation waited over 100 ms for the writers of
kotlinx-coroutines-core's 903 class files. So one more goroutine
(`driver.ahead`) creates the class files, empty, while the sources are
parsed and checked, and the writers then only fill them:

- It starts with the compile, with the names of the classes the last
  compile to the directory wrote, which `Options.Libraries` keeps (a
  `kc -serve` process has one; 64 directories at most). When the files
  are parsed it gets the classes they declare, nested ones and file
  facades too. Only the last compile's names include lambdas' and
  continuations' classes, so a process's first compile creates about
  half of the files ahead.
- The names are a guess that nothing depends on. A class that isn't
  among them is created when it is written. It creates only files that
  aren't there (`O_EXCL`), and notes them and the directories it makes.
- When the writers are done it removes the files it created that no
  class was written to, if they are still empty, and the directories it
  made that are left empty. A compile that fails before code generation
  removes all of them, so it leaves the directory as it found it. A
  `kc` that is killed can leave empty class files.

`-time`'s `create` line has what it did, and the `write` line how long
code generation waited for the writers, at their queue when it was full
and at its end.

### The JVM ABI

Codegen writes what `kotlinc` writes, so code compiled by `kotlinc`
against `kotlinc`'s build of a library links against `kc`'s, and Java
sees the same API. `bench/apidump`, `bench/metadump` and `bench/annodiff`
compare a build's API, metadata and annotations with `kotlinc`'s; on
kotlinpoet they match, and kotlinpoet's tests pass on `kc`'s build (see
[Survey of real code](survey.md#kotlinpoet-end-to-end)). The less obvious
parts:

- **Classes.** Data classes, enums, objects, companions, class
  delegation (`$$delegate_N`), bridges and `name$default` methods as
  `kotlinc` writes them. A `finally` block is copied to every exit; in
  an inline function's method, `InlineMarker.finallyStart` and
  `finallyEnd` bracket each copy, by which inliners in other modules find
  the block that a jump out of an inlined lambda runs. A
  class implementing Kotlin's read-only collections gets the bridges and
  `UnsupportedOperationException` stubs `kotlinc` adds for Java
  (`codegen/collections.go`).
- **Anonymous, local and inner classes.** An object expression's class is
  declared and checked where the checker meets it, in a capture frame like
  a lambda's, so its captures (`this$0` included) are known; its
  constructor stores them in fields, and each method copies them to the
  locals the captured variables use. A local class is a named object
  expression. An inner class takes its outer instance first.
- **Properties.** A backing field exists if an accessor is default, uses
  `field` or is `external`. Delegated properties are rewritten by the
  parser into `x$delegate` and accessors calling `getValue`/`setValue`
  with a `KProperty` from `$$delegatedProperties`, left out where an
  inline `getValue` doesn't read it (`by lazy`). A property delegated to
  a property reference, `val x by s::p` (`check/refdelegate.go`), has no
  delegate, as `kotlinc`'s: its accessors read and write `p` on the
  receiver, kept in `x$receiver` unless they can evaluate it again, and
  a static `getX$delegate`, which metadata names, makes the reference
  for `KProperty.getDelegate`.
- **Lambdas** that aren't inlined are private static methods created
  through `invokedynamic` and `LambdaMetafactory`, named as `kotlinc`
  names them (`main$lambda$0`, `x_delegate$lambda$0` in `x`'s delegate);
  local functions are `main$g`. As `kotlinc`'s, a lambda's method takes
  and returns the lambda's own types, which the call site's instantiated
  type boxes, and takes `this` among the captures where the body first
  uses it (`Lambda.ThisAt`); an object's lambdas read its instance
  rather than capture it. Without the standard library, function types
  are `kc/jvm/functions/FunctionN` interfaces written to the output
  directory.
- **Value classes** (`internal/types/value.go`, `codegen/value.go`) are
  their underlying value where the type is known, and boxed as `Any`,
  interfaces, type arguments and nullable types where `null` must stay
  apart; `types.Unboxed` decides. Members are static `-impl` methods, and
  functions taking value classes get `kotlinc`'s mangled names
  (`take-ggICe2c`). The members with bodies that a value class inherits
  from Kotlin interfaces, and `Any`'s `toString` and `hashCode`, have
  static `-impl` methods too, which callers holding the value call
  without boxing it (`inheritedImpl`). A type parameter bounded by one, or by a primitive
  type, is held as its bound (`types.HeldAs`), in descriptors and names
  too, and `codegen/heldparams.go` gives expressions that type. A
  parameter with a default value is boxed in `name$default`, and in a
  composable that takes the masks itself, if `null` couldn't stand for
  an omitted one otherwise (`types.BoxedDefault`). `==` and `equals` with a value of a value class on
  the left call its `equals-impl0` (both values unboxed, of the class) or
  `equals-impl` (the other boxed), as `kotlinc`'s `specializeEqualsCall`
  makes them, null-checking a nullable side first; unsigned numbers
  compare as numbers (`codegen/cond.go`, `valueEquals`).
- **ABI details.** Internal names end with the module name
  (`emit$kotlinpoet`), `META-INF/<module>.kotlin_module` lists facades,
  private members are reached through `access$` methods, `@JvmName`,
  `@JvmStatic`, `@JvmOverloads`, `@JvmField`, `@JvmMultifileClass` and
  `external` work as with `kotlinc`, and consts are folded and inlined.
  Interface bodies are default methods, and with `-jvm-default=enable`,
  the default as in `kotlinc`, static methods of `DefaultImpls` classes
  too; `no-compatibility` leaves those out, and `disable` puts the
  bodies there alone.
- **Metadata** (`codegen/meta.go`, `kmeta/encode.go`) is written for
  facades, classes and synthetic classes, so `kotlinc` and
  `kotlin-reflect` see `kc`'s classes as Kotlin.
- **`when`** (`codegen/switch.go`) is a `tableswitch` or `lookupswitch`
  where `kotlinc`'s `SwitchGenerator` makes one: every condition an `==`
  of the subject (or of one local, without a subject) and an `Int`,
  `Char` or `String` constant, with no guards, `is` or `in`, and more
  than one case (for strings, more than two hash codes). Strings switch
  on `hashCode()` and then compare with `equals`. An enum subject is
  first mapped to an `int` through `<Owner>$WhenMappings`, whose arrays
  hold each entry's index by its `ordinal()`, as `kotlinc`'s enum `when`
  lowering assigns the indices: by class, in the order of the
  `when`s (inner first) and of the entries in them, the class being the
  innermost that `kotlinc` has at that point (a local class, object or
  suspend lambda, but not a lambda). A guard, `is` or `in` keeps the
  if-chain, comparing the mapped `int`.
- **String concatenation** (`codegen/concat.go`) is built as `kotlinc`
  builds it. Templates, `String` `+` chains and `toString()` calls in
  them are flattened into one list, adjacent constants folded. One value
  is `String.valueOf` (a value class's `toString-impl`). Below Java 9,
  or with `-Xstring-concat=inline`, the rest is a `StringBuilder`, whose
  `append` overload follows the Kotlin type (`append(C)` for a
  one-character constant; a temporary builder from 23 values). From 9
  on it is `StringConcatFactory.makeConcatWithConstants` (`makeConcat`
  with `-Xstring-concat=indy`): constants go in the recipe, each value
  is passed as its own JVM type (a generic call's result as `Object`,
  unboxed), a call takes at most 199 slots, and the recipe and its
  constants are split to fit the constant pool. Data, value and
  annotation classes' `toString` and `+=` on a `String` are built the
  same way.
- **Generic signatures, annotations and null checks** are written as
  `kotlinc` writes them (`codegen/signature.go`, `annotations.go`,
  `nullcheck.go`), as are `LineNumberTable` and `LocalVariableTable`.

## Inlining

**The program's inline functions** are copied from the AST
(`codegen/inlinefun.go`): arguments go to new locals that the body's
parameters become, and a lambda the body only invokes (decided from the
body's syntax) isn't created but generated at the invoke, as the
caller's code. Since the AST is shared, a copy saves and restores its
variables' locals, for copies nested through lambdas.

A crossinline parameter may also be invoked in the body's lambdas and
object expressions (`FunDecl.CopiedNested`); its lambda is then
`Lambda.Copied`, and the checker records its captures as a closure's,
boxing the vars it assigns. Each copy, under `inlineMu`, replaces the
parameter in the nested code's captures by the lambda's captures, and
by a synthetic `this$0` local holding the caller's `this` when the
lambda uses it (`codegen/copied.go`). The object expressions' classes
are already renamed per copy (`nameObjects`), so they get those as
fields. A gen for that nested code inherits the copies around it
(`gen.copied`), and an invoke of the parameter there generates the
lambda's body, reading the caller's variables from the captures and its
`this` from `this$0`. Where that can't work (a local function or class
uses the parameter, a nested suspend or composable lambda or an object
with classes of its own invokes it, or the lambda uses a value class's
`this`), the copy makes the lambda an object in a local first, as for a
parameter that isn't inlinable. Reified type
arguments (`syntax.Call.Reified`) are substituted in the copy. The
function's own method, which other modules copy, marks reified operations
with `Intrinsics.reifiedOperationMarker`, as `kotlinc` does. A copy with
reified type arguments copies the object expressions' classes too, and
with them those of the object expressions in their members
(`ClassDecl.InlineFun`).

A suspend lambda in the body has a class of its own, which only the
function's file generates: every copy, in any file, creates objects of
it, so it is public unless the function is private. A copy with reified
type arguments has them in the lambda's code, so it generates a class of
its own instead, `Caller$method$$inlined$f$N` (`nameCopy`). The files of
a program are generated in parallel, and each class must come from one of
them: if two wrote a class of the same name, the last would count, and
the output would depend on scheduling (`TestParallelInlineLambdas`).

**Library inline functions** are copied from bytecode. The checker reads
a body on the first call that resolves to it. `internal/inline` follows
its control flow: a function-typed parameter the body only loads and
invokes is inlinable; one that is stored or passed on gets a lambda
object. Bodies already contain their own inline calls, so one level is
enough. A test analyzes the 2,742 inline functions of the default
imports: all can be inlined, and 1,912 of their 1,957 function-typed
parameters are inlinable.

Another 43 (`sortedBy`'s, `thenBy`'s, `Iterable { }`'s) go into the
constructor of a lambda or object, a template (`inline.Regen`), as
kotlinc's inliner sees them: `LoadTemplates` reads its class, whose
constructor must only store its parameters and call its superclass's,
and analyzes its methods with a field parameter for each field that
keeps a lambda, loaded by `aload_0; getfield` or from a local that only
holds it. A parameter whose fields they only invoke is `IntoTemplate`;
the checker marks its lambda `Template` when the call passes lambdas for
all the template's such parameters, and records its captures, as a
closure's. The copy then regenerates the class (`codegen/regen.go`),
`Caller$f$$inlined$name$N`: the template's other fields, `this$0` and
the captures, `$x$inlined`, are its fields, its constructor's call takes
the captures in place of the lambdas, and its methods are the template's
copied as inline bodies whose field parameters are the lambdas, in a gen
that reads the captures from the fields, as a lambda class's methods do.

Copying a body (`codegen/inline.go`):

- **Locals.** Each slot gets a new local per kind of value, since bodies
  reuse slots. Reference locals are `Object`, cast after each load,
  keeping the assembler's one-type-per-local rule.
- **Frames.** Each of the body's frames becomes a label with that frame,
  the caller's values below the body's on the stack.
- **Handlers** are copied with mapped ranges.
- **Reified operations** that markers flag use the call's type argument.
  An object using the type parameters (`filterIsInstance`'s
  `{ it is R }`) is a template class (`inline.Template`) that each copy
  copies, renamed in its constant pool, with the markers made `nop`s so
  offsets and frames stay valid. In the method of an inline function
  whose own reified type parameter is the type argument, the copy keeps
  its markers, renamed to that parameter, and the method creates it after
  `Intrinsics.needClassReification()`, as `kotlinc`'s does: other modules'
  copies of the method, by `kc` or `kotlinc`, copy the class in turn.
  As `kotlinc`'s reifier, a check against a nullable type argument
  (`is String?`) is true for null, and a cast to a non-null one
  (`as String`) throws for null: in a template, both are written in the
  bytes of the marker and the operation.

An inlined lambda's body is generated at each invoke, with no capture
boundary; `return@label` jumps to its end, and a plain `return`, `break`
or `continue` leaves the enclosing function's code. The invoke passes and
returns `Object`s, but as in `kotlinc`'s inliner, a primitive that the
body boxes in the invoke's basic block only to pass it (`Integer.valueOf`
before `forEach`'s call) goes to a lambda parameter of that primitive's
type as it is, and a result that the body unboxes right after the call
(`checkcast Number; intValue()`, or a `pop`) is left as the lambda's
primitive, or not at all: `internal/inline` finds both (`Param.Boxes`,
`Param.Unboxes`), and the copy leaves them out.

A boxed primitive that goes further, through the body's locals, a
`compareTo`, a join or its result, is a web (`inline.Web`, as `kotlinc`'s
`RedundantBoxingMethodTransformer` finds them): the references that only
carry it from where it enters, a parameter's argument or an inlined
lambda's result, to where it is used, a lambda's argument, a
`Comparable.compareTo` of two of its values, an unboxing call or the
body's `areturn`, with checkcasts to the box's supertypes between. Any
other use of a value leaves the web out. At a call, the copy keeps a web
as a primitive `P` if every lambda that gives or takes its values does so
as `P`, the caller boxed each argument that enters it from a `P`, and
the call's result, if it returns one, is a `P` (`inliner.webs`): its
locals and the frames that meet with its values hold `P`, its
`compareTo` is `if_icmpXX`, `lcmp` or `Float`/`Double.compare`, and the
call leaves its result as `P` for the coercion after it (`gen.inlinedPrim`).
The caller's box goes away where nothing since refers to its offset
(`Code.MarkBox`, `Code.RemoveBox`); otherwise the copy unboxes it again.
In a suspend function's state machine only a web without a local of the
body's own, a `compareTo` or a join, and not both an argument and the
result, is kept as `P`, as `kotlinc`'s inliner does there: its spills
are `kotlinc`'s (`testdata/spillcleanup`).

The program's own inline functions, copied from their AST rather than
their bytecode, have webs of their own (`codegen/srcwebs.go`), found
once for each function from its tree: the parameters, extension receiver
and locals of a type parameter's type, the invokes of its function-typed
parameters and the `if`s that join their values, joined where one is
another's initializer, assigned value, invoke argument, branch or result
(`return`, or the expression body). Any other use, a mention in a nested
lambda, object, local function or class, or a parameter with a default
value, leaves the web out. At a call the copy keeps a web as `P` on the
same terms as a library body's (`keptWebs`): its locals are `P`'s
(`VarStmt`, `assign`), its values are generated as `P` (`webExpr`), each
entering argument is unboxed, or its box removed, as it is stored
(`storeEntering`), and the copy leaves its result as `P`
(`gen.inlinedPrim`). A load of one of its locals anywhere else boxes it
again (`loadStorage`). `Code.RemoveBox` moves the ranges of the local
variable table that start or end after the box it removes.

**Debug information** of inlined code is `kotlinc`'s (`codegen/smap.go`,
`classfile/smap.go`), so debuggers step into inline functions and stack
traces name their lines:

- **Lines.** A copy's lines are numbered past the end of the class's
  source file. The class's SMAP (its `SourceDebugExtension` attribute,
  and the `@kotlin.jvm.internal.SourceDebugExtension` annotation) maps
  them back. Its Kotlin stratum gives the function's file and line, and
  its KotlinDebug stratum the line of the call in the class's file.
  `classfile.SMAP.Map` allocates ranges as `kotlinc`'s `SourceMapper`
  does: it reuses the file's last or first range for the same call, and
  extends the class's last range by up to 10 lines. A library body's
  lines past its own file's end go through the body's SMAP (`ParseSMAP`).
  As `kotlinc`'s `SourceMapCopier`, a copy maps each of the body's lines
  once, when it reaches it. An inline-only function's lines aren't kept.
  An inlined lambda whose code starts on the line before it first gets
  a line of `kotlinc`'s `fake.kt`. `TestSMAP` compares the SMAPs with
  `kotlinc`'s.
- **Markers.** A copy has a local `$i$f$name` that is 0 for its length,
  as does an inline function's own method. Each inlined lambda has
  `$i$a$-fn-Class`, where `Class` is the name `kotlinc` would give the
  lambda's class (`LambdaNames`: the enclosing function's class and
  name, the local variable it initializes, and its number there).
- **Locals.** A copy's locals and parameters are named `name$iv`, with
  one `$iv` for each copy they are in. A receiver is `$this$fn$iv`, a
  member's `this` is `this_$iv`, and a library body's locals are named
  from its `LocalVariableTable`. State machines zero the markers instead
  of saving them, as `kotlinc`'s do.

**The operand stack is empty** where an inlined body or inlined lambda
starts, as with `kotlinc` (`codegen/spill.go`): the values on it (a
receiver, earlier arguments, `s` in `s += f(i)`) go to new locals and
come back below the result. A handler needs that anyway, and HotSpot
compiles a loop on stack replacement only if its backward branch has an
empty stack, so a method that runs one long loop would otherwise stay in
the interpreter. A loop statement inside an expression (a `when` branch
that is an argument), `Array(n) { ... }`'s loop and an annotation
implementation's copy of a `KClass` array do the same. Values below the start of an
enclosing loop, inlined body or lambda stay, for jumps out of it, but
those spilled theirs too. An object that `new` created and isn't
constructed yet can't be stored: a constructor call whose arguments
inline code, loop or `try` evaluates them first, into locals, and then
creates the object, as `kotlinc` does. In a call where two or more
arguments inline code, the arguments before each of those wait in locals
(`heldArgs`) instead of all moving at each one, so the code grows with
the number of arguments, not its square. `TestRun` checks that no backward
branch in the test programs has values on the stack.

## Coroutines

A suspend function takes a `Continuation` last and returns an `Object`,
its result or `COROUTINE_SUSPENDED`, as with `kotlinc`. One whose every
suspension point is a tail call passes its continuation on. Any other is
a state machine, built in the single pass of code generation, without
transforming bytecode afterwards:

- On entry it finds or creates its continuation (a `ContinuationImpl`
  with `label` and spill fields). If `label` isn't 0 it jumps to a
  `tableswitch` at the end of the method, since resume points aren't known
  before the body is generated.
- A suspension point spills the stack (`Code.Spill`), saves locals in
  fields (`L$0`, `I$0`...), sets `label` and calls. An assembler hook,
  `Code.OnCall`, adds the suspension check after the next call
  instruction, so all of codegen's call paths work unchanged.
- The resume point is a label with the dispatch's frame
  (`Code.NewFrameLabel`) that restores the locals; it is a gap in the
  surrounding `try` ranges.

A point saves what `kotlinc` saves. Dead references go through
`SpillingKt.nullOutSpilledVariable`, and a liveness analysis at the end
turns the calls for live ones into `nop`s (`internal/classfile/live.go`:
the sets of live locals, one per instruction that reads or writes a
local or jumps, are rows of one array). Temporaries are saved only
where they may be read again: those of a statement are dead after it,
and those of a library inline function's copy are judged by a liveness
analysis of the function's bytecode (`internal/inline/live.go`), which
also leaves out, as `kotlinc`, those that hold null there, restored as
null. As `kotlinc`'s, a point also stores null in the reference fields
that the points before it may have filled and it doesn't use, so that
the suspended coroutine doesn't keep their objects: it emits the stores
for the fields used so far, and, in a loop or a `tailrec` function, a `goto` to a stub at the end
of the method for the fields only later points use; once the method is
complete, the points before each are found in the same traces
(`Code.Preceding`), and the stores and gotos it doesn't need become
`nop`s. Continuation classes carry
`@DebugMetadata`. A suspend lambda is its own continuation, a
`SuspendLambda` subclass. Suspension points in inlined code belong to the
caller's state machine; library inline suspend functions are copied from
their `name$$forInline` methods, whose `InlineMarker` calls bracket each
point, and the program's public inline suspend functions get such
methods for `kotlinc`.

`TestCoroutineShapes` compiles the coroutine test programs with both
compilers and compares their continuation and lambda classes; the
differences are listed in `testdata/coroutine-shapes.golden`.

## Compiler plugins

With `-compose`, `-serialization`, `-parcelize` and `-metro`, `kc` compiles as `kotlinc` does with those plugins. Each declares the members its plugin adds as source before the file is checked, and fills in bodies that depend on property types once those are known:

- **Compose** (`codegen/compose.go`, `skip.go`, `stability.go`,
  `singletons.go`): `$composer`, `$changed` and `$default` parameters,
  restart groups that skip unchanged arguments, and composable lambdas,
  with those capturing nothing in `ComposableSingletons`. As with
  `kotlinc`, open members, local composables and value classes' getters
  get no restart group, references to composables are remembered function
  references, of a `KComposableFunctionN` where no function type is
  expected, and composable properties' getters, abstract ones too,
  take the Composer. An object's `@JvmStatic` composable is a static
  method whose restart lambda doesn't capture the object, and a value
  class's composable is a static method whose restart lambda captures
  the underlying value. A composable annotated `@JvmOverloads` gets no
  overloads, as with `kotlinc`. A return out of the lambda of an inline
  composable ends the groups opened since the function or lambda it
  returns from started, those the inline function opened too, with the
  Composer's `endToMarker` and the marker its body took, as `kotlinc`'s
  plugin does. A delegated composable is a composable member whose body
  calls the delegate's, which restarts as a function does. One that takes
  its omitted arguments' masks itself takes a parameter with a default
  value as `name$default` takes other functions' (`types.TakesMasks`):
  boxed if its underlying value can't be `null`, and as a nullable type
  in the hash of its mangled name. As `kotlinc`'s plugin does, `kc` keeps
  a hidden method under the name and descriptor it had before, for code
  compiled against those (`types.ComposeCompat`).
- **kotlinx.serialization** (`check/serialization.go`, `codegen/serial.go`):
  the `$serializer` object, `serializer()`, `write$Self` and the
  deserialization constructor. A generic class's `$serializer` is a class
  whose constructor takes its type arguments' serializers, which
  `serializer(...)` and `write$Self` take too, and the class keeps a
  static `$cachedDescriptor` for the deserialization constructor's
  missing-field exception.
- **All-open and no-arg** (`check/allopen.go`, `codegen/noarg.go`): these
  two, kotlin-spring's and kotlin-jpa's, are on with their options
  (`-P plugin:org.jetbrains.kotlin.allopen:preset=spring`). A class counts
  as annotated through its annotations' own annotations, and through its
  supertypes, the class path's too, as in FIR. All-open sets the modality of
  the class and its members where none is written, before supertypes are
  checked; private members are open only in the class file, as smart casts
  and inline functions still take them as final. No-arg adds a hidden
  constructor after the constructors are resolved.
- **Parcelize** (`check/parcelize.go`): `describeContents`,
  `writeToParcel`, a `C$Creator` class and `CREATOR`, which write and read
  each property as kotlinc's serializer for its type does: a generic
  class's as its type erased, each type parameter as its erased bound,
  which the class's constructor is called with as type arguments that a
  plugin's code needn't keep within their bounds; an unsigned integer,
  an array of them or a `Duration` as its underlying value, which the
  plugin's code reaches with an intrinsic only it can call,
  `` `kc$coerce`<T>(x) ``, that converts between a value class and its
  underlying type; a `@DataClass` one by its properties; an immutable
  collection of kotlinx's as a list, set or map, converted with an
  extension that the plugin's code calls by its qualified name in
  backticks, which only it can; a `@RawValue` one with `writeValue`, and
  one
  that a `@TypeParceler` or `@WriteWith` names a `Parceler` for with it; or
  a class's `Parceler` companion object, which writes the class itself.
- **Metro** (`check/metro.go`, `metroplan.go`, `metrograph.go`, `metroannot.go`): what a dependency graph returns depends on the resolved types of every binding, so a module that uses Metro is checked twice. `PlanMetro` first resolves the program's signatures and annotations, and the bindings of each `@DependencyGraph`, and writes what Metro adds as Kotlin: a graph's `Impl` class, whose private functions call `@Inject` constructors and `@Provides` members directly and hold scoped values in `kotlin.Lazy`, its companion object, which `createGraph` and `createGraphFactory` calls become, an inner class for each `@GraphExtension` it creates, which uses its parent's bindings and scopes, a contributing class's nested `MetroContributionTo...` interface of `@Binds` functions, and its hint in package `metro.hints`. Before that, `MetroPrePlan` (`metroassistedgen.go`, `metrocontribprov.go`) adds the declarations that Metro generates and the program may name, the assisted factories of `generate-assisted-factories` and the contribution holders of `generate-contribution-providers`, and the files are parsed again with them; `metroInsert` adds the plan's top-level declarations to their files as it adds classes' members. The files, parsed again, are then checked and compiled with those members added. A graph finds the class path's contributions as Metro's does, by their hints and nested contribution interfaces, so it merges modules compiled by `kotlinc` with Metro and modules compiled by `kc`. With `kc`'s option `generate-factories=true`, `metrofactory.go` also writes Metro's factory classes, members injectors and provider factories as nested Kotlin classes, and Metro's metadata, which `syntax.ClassDecl.PluginData` carries to the class's Kotlin metadata, so that a graph that `kotlinc` compiles can use the module (see [metro-factories.md](metro-factories.md)); without it, such a graph can't. Bindings' types from a graph's generic supertypes, assisted factories, injected members and `@Includes` containers are substituted with the type arguments, as `Checker.memberSubst` gives them. Metro's annotation and wrapper roles are sets of classes, `mRoles`, to which the javax, Jakarta, Dagger, Anvil, Guice, kotlin-inject and kotlin-inject-anvil interop options and the `custom-*` options add; a custom `Provider` or `Lazy` request becomes an object expression implementing the type's single abstract no-argument member, a lazy one memoized with `kotlin.lazy`. Graph type parameters and the options that Metro marks experimental are not supported, and say so.
