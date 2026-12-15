package syntax

import "regexp"

// syntaxErrorNames gives kotlinc's names to the errors of kc's parser and
// lexer, and of lowering a psi tree, which share their messages: kotlinc
// reports most of them as syntax errors (SYNTAX), and those that its raw
// FIR builder or its checkers find in what its grammar accepts under
// names of their own. The first pattern that matches a message names it.
var syntaxErrorNames = []struct {
	re   *regexp.Regexp
	name string
}{}

func init() {
	for _, n := range [][2]string{
		{`^names _, __, ___, \.\.\. are reserved in Kotlin`, "UNDERSCORE_IS_RESERVED"},
		{`^names _, __, ___, \.\.\., can be used only in back-ticks`, "UNDERSCORE_USAGE_WITHOUT_BACKTICKS"},
		{`^multiple labels are forbidden`, "MULTIPLE_LABELS_ARE_FORBIDDEN"},
		{`^unresolved reference: `, "UNRESOLVED_REFERENCE"},
		{`^local enum classes are not allowed`, "NESTED_CLASS_NOT_ALLOWED"},
		{`^named object( '.*')? cannot be local`, "LOCAL_OBJECT_NOT_ALLOWED"},
		{`^'interface' is not allowed here: local interfaces`, "LOCAL_INTERFACE_NOT_ALLOWED"},
		{`^modifier '.*' is not applicable (to|here)`, "WRONG_MODIFIER_TARGET"},
		{`^repeated '.*'$`, "REPEATED_MODIFIER"},
		{`^modifier '.*' is incompatible with '.*'`, "INCOMPATIBLE_MODIFIERS"},
		{`^this annotation is not applicable to target '.*' and use-site target`, "WRONG_ANNOTATION_TARGET_WITH_USE_SITE_TARGET"},
		{`^repeated context parameter lists`, "MULTIPLE_CONTEXT_LISTS"},
		{`^context parameters must be named`, "CONTEXT_PARAMETER_WITHOUT_NAME"},
		{`^context parameters cannot have default values`, "CONTEXT_PARAMETER_WITH_DEFAULT"},
		{`^context parameters (are unsupported|on (enum entries|classes|constructors|primary constructors|property accessors|type aliases|initializers|backing fields|value parameters) are unsupported)`, "UNSUPPORTED"},
		{`^delegated property cannot have context parameters`, "UNSUPPORTED"},
		{`^named context parameters in function types are unsupported`, "NAMED_CONTEXT_PARAMETER_IN_FUNCTION_TYPE"},
		{`^anonymous functions can't have default values`, "ANONYMOUS_FUNCTION_PARAMETER_WITH_DEFAULT_VALUE"},
		{`^type parameters must be placed before the name of the function`, "DEPRECATED_TYPE_PARAMETER_SYNTAX"},
		{`^type parameter annotations are not allowed inside where clauses`, "ANNOTATION_IN_WHERE_CLAUSE_ERROR"},
		{`^'.*' does not refer to a type parameter of this declaration`, "NAME_IN_CONSTRAINT_IS_NOT_A_TYPE_PARAMETER"},
		{`^type parameters are not allowed for objects`, "TYPE_PARAMETERS_IN_OBJECT"},
		{`^type parameters are not allowed for anonymous functions`, "TYPE_PARAMETERS_NOT_ALLOWED"},
		{`^local variables are not allowed to have type parameters`, "LOCAL_VARIABLE_WITH_TYPE_PARAMETERS"},
		{`^setter return type must be Unit`, "WRONG_SETTER_RETURN_TYPE"},
		{`^use the 'constructor' keyword after the modifiers of the primary constructor`, "MISSING_CONSTRUCTOR_KEYWORD"},
		{`^this variable must either have an explicit type or be initialized`, "VARIABLE_WITH_NO_TYPE_NO_INITIALIZER"},
		{`^a class literal needs a class or a value before ::`, "UNSUPPORTED_CLASS_LITERALS_WITH_EMPTY_LHS"},
		{`^the value is out of range`, "INT_LITERAL_OUT_OF_RANGE"},
		{`^invalid (float|double) literal`, "FLOAT_LITERAL_OUT_OF_RANGE"},
		{`^use 'L' instead of 'l'`, "WRONG_LONG_SUFFIX"},
		{`^unsupported leading zeros in an integer literal`, "INT_LITERAL_WITH_LEADING_ZEROS"},
		{`^illegal underscore`, "ILLEGAL_UNDERSCORE"},
		{`^(illegal escape|invalid unicode escape)`, "ILLEGAL_ESCAPE"},
		{`^empty character literal`, "EMPTY_CHARACTER_LITERAL"},
		{`^too many characters in a character literal`, "TOO_MANY_CHARACTERS_IN_CHARACTER_LITERAL"},
		{`^unterminated character literal`, "INCORRECT_CHARACTER_LITERAL"},
		{`^('val'|'var'|'.*') on catch parameter is not allowed`, "VAL_OR_VAR_ON_CATCH_PARAMETER"},
		{`^'(val|var)' on function parameter is not allowed`, "VAL_OR_VAR_ON_FUN_PARAMETER"},
		{`^'(val|var)' on loop parameter is not allowed`, "VAL_OR_VAR_ON_LOOP_PARAMETER"},
		{`^'(val|var)' on secondary constructor parameter is not allowed`, "VAL_OR_VAR_ON_SECONDARY_CONSTRUCTOR_PARAMETER"},
		{`^modifier 'vararg' is only allowed on parameters`, "WRONG_MODIFIER_TARGET"},
		{`^delegated property cannot have accessors with non-default implementations`, "ACCESSOR_FOR_DELEGATED_PROPERTY"},
		{`^a 'val'-property cannot have a setter`, "VAL_WITH_SETTER"},
		{`^a type annotation is required on a value parameter`, "VALUE_PARAMETER_WITHOUT_EXPLICIT_TYPE"},
		{`^the package name has characters the JVM doesn't allow`, "INVALID_CHARACTERS"},
		{`^(a local function|an anonymous function) must have a body`, "NON_MEMBER_FUNCTION_NO_BODY"},
		{`^anonymous functions with names are prohibited`, "ANONYMOUS_FUNCTION_WITH_NAME"},
		{`^function declaration must have a name`, "FUNCTION_DECLARATION_WITH_NO_NAME"},
		{`^the expression cannot be a selector`, "ILLEGAL_SELECTOR"},
		{`^illegal variable declaration in 'when' subject`, "ILLEGAL_DECLARATION_IN_WHEN_SUBJECT"},
		{`^a catch parameter cannot have a default value`, "CATCH_PARAMETER_WITH_DEFAULT_VALUE"},
		{`^constructors are not allowed for objects`, "CONSTRUCTOR_IN_OBJECT"},
		{`^local extension properties are not allowed`, "LOCAL_EXTENSION_PROPERTY"},
		{`^typealias should expand to a class`, "TYPEALIAS_SHOULD_EXPAND_TO_CLASS"},
		{`^this syntax is reserved for future use: safe callable references`, "SAFE_CALLABLE_REFERENCE_CALL"},
		{`^deprecated syntax: use '\|\|' instead of commas in a when-condition`, "COMMA_IN_WHEN_CONDITION_WITHOUT_ARGUMENT"},
		{`^confusing branch condition`, "CONFUSING_BRANCH_CONDITION_ERROR"},
		{`^unexpected trailing lambda on a new line`, "UNEXPECTED_TRAILING_LAMBDA_ON_A_NEW_LINE"},
		{`^only one lambda expression is allowed outside a parenthesized argument list`, "MANY_LAMBDA_EXPRESSION_ARGUMENTS"},
		{`^for-loop range must have an 'iterator\(\)' method`, "ITERATOR_MISSING"},
		{`^annotations cannot be used as annotation arguments`, "ANNOTATION_USED_AS_ANNOTATION_ARGUMENT"},
		{`^assignments are not expressions`, "ASSIGNMENT_IN_EXPRESSION_CONTEXT"},
		{`^expected an expression, found a (loop|declaration)`, "EXPRESSION_EXPECTED"},
		{`^at least one leading whitespace is required`, "LEADING_WHITESPACE_REQUIRED"},
		{`^at least one trailing whitespace is required`, "TRAILING_WHITESPACE_REQUIRED"},
		{`^unsupported \[`, "UNSUPPORTED"},
		{`^the feature ".*" is experimental`, "UNSUPPORTED_FEATURE"},
		{`^initializer required for destructuring declaration`, "INITIALIZER_REQUIRED_FOR_DESTRUCTURING_DECLARATION"},
	} {
		syntaxErrorNames = append(syntaxErrorNames, struct {
			re   *regexp.Regexp
			name string
		}{regexp.MustCompile(n[0]), n[1]})
	}
}

// ErrorName returns kotlinc's name for msg, an error of kc's parser or
// lexer or of lowering a psi tree: SYNTAX but for those syntaxErrorNames
// names otherwise.
func ErrorName(msg string) string {
	for _, n := range syntaxErrorNames {
		if n.re.MatchString(msg) {
			return n.name
		}
	}
	return "SYNTAX"
}

// ErrorLines are, by line, the first columns of a file's syntax errors
// on the lines recovery left code out of, and where the code left out
// ends on the line. The checker's errors on such a line are left out if
// they are at or after the syntax error and before the end of what was
// left out: they may be about what was left out from there. Those before
// it are about code kotlinc's parser read as kc's did, and kotlinc
// reports them too, as it does those on a line whose code recovery kept,
// with an invalid expression for what is missing, and those after what
// was left out on the line, in code recovery kept.
type ErrorLines map[int]errorLine

type errorLine struct {
	col int // the first syntax error's
	end int // the column the code left out ends at, or 0 if it goes on past the line
}

// NewErrorLines returns the ErrorLines of the syntax errors at ps in f.
func NewErrorLines(f *File, ps []Pos) ErrorLines {
	ls := ErrorLines{}
	for _, p := range ps {
		end, lost := f.lostOn(p.Line)
		if !lost {
			continue
		}
		if l, ok := ls[p.Line]; !ok || p.Col < l.col {
			ls[p.Line] = errorLine{col: p.Col, end: end}
		}
	}
	return ls
}

// lostOn reports whether recovery left out code on line n of f, or f
// wasn't lowered, and the column that code ends at on the line, 0 if it
// goes on past it.
func (f *File) lostOn(n int) (end int, lost bool) {
	if f == nil {
		return 0, true
	}
	if f.Lost == nil {
		return 0, false
	}
	for _, s := range f.Lost.Dropped {
		if s.From.Line <= n && n <= s.To.Line {
			if s.To.Line > n {
				return 0, true
			}
			if !lost || end != 0 && s.To.Col > end {
				end = s.To.Col
			}
			lost = true
		}
	}
	return end, lost
}

// Hides reports whether a checker's error at p is left out.
func (ls ErrorLines) Hides(p Pos) bool {
	l, ok := ls[p.Line]
	return ok && p.Col >= l.col && (l.end == 0 || p.Col < l.end)
}
