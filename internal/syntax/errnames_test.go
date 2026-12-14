package syntax

import "testing"

// TestErrorName checks kotlinc's names of syntax errors whose code
// kotlinc's grammar accepts and its checkers report.
func TestErrorName(t *testing.T) {
	for _, tc := range []struct{ msg, name string }{
		{"'var' on function parameter is not allowed", "VAL_OR_VAR_ON_FUN_PARAMETER"},
		{"'val' on secondary constructor parameter is not allowed", "VAL_OR_VAR_ON_SECONDARY_CONSTRUCTOR_PARAMETER"},
		{"'val' on catch parameter is not allowed", "VAL_OR_VAR_ON_CATCH_PARAMETER"},
		{"'var' on loop parameter is not allowed", "VAL_OR_VAR_ON_LOOP_PARAMETER"},
		{"modifier 'vararg' is only allowed on parameters", "WRONG_MODIFIER_TARGET"},
		{"delegated property cannot have accessors with non-default implementations", "ACCESSOR_FOR_DELEGATED_PROPERTY"},
		{"a 'val'-property cannot have a setter", "VAL_WITH_SETTER"},
		{"a type annotation is required on a value parameter", "VALUE_PARAMETER_WITHOUT_EXPLICIT_TYPE"},
		{"the package name has characters the JVM doesn't allow: a<b", "INVALID_CHARACTERS"},
		{"a local function must have a body", "NON_MEMBER_FUNCTION_NO_BODY"},
		{"an anonymous function must have a body", "NON_MEMBER_FUNCTION_NO_BODY"},
		{"anonymous functions with names are prohibited", "ANONYMOUS_FUNCTION_WITH_NAME"},
		{"function declaration must have a name", "FUNCTION_DECLARATION_WITH_NO_NAME"},
		{"the expression cannot be a selector (occur after a dot)", "ILLEGAL_SELECTOR"},
		{"a catch parameter cannot have a default value", "CATCH_PARAMETER_WITH_DEFAULT_VALUE"},
		{"constructors are not allowed for objects", "CONSTRUCTOR_IN_OBJECT"},
		{"local extension properties are not allowed", "LOCAL_EXTENSION_PROPERTY"},
		{"modifier 'out' is not applicable to 'star projection'", "WRONG_MODIFIER_TARGET"},
		{"modifier 'lateinit' is not applicable to 'local variable'", "WRONG_MODIFIER_TARGET"},
		{"unsupported [default value of parameter in function type]", "UNSUPPORTED"},
		{"context parameters on value parameters are unsupported", "UNSUPPORTED"},
		{"context parameters are unsupported in this position", "UNSUPPORTED"},
		{LeadingWhitespaceMsg, "LEADING_WHITESPACE_REQUIRED"},
		{TrailingWhitespaceMsg, "TRAILING_WHITESPACE_REQUIRED"},
		{"typealias should expand to a class, an interface or an object, not a type parameter", "TYPEALIAS_SHOULD_EXPAND_TO_CLASS"},
		{"this syntax is reserved for future use: safe callable references", "SAFE_CALLABLE_REFERENCE_CALL"},
		{"expected the body of an anonymous function", "SYNTAX"},
		{"Expecting an argument", "SYNTAX"},
	} {
		if got := ErrorName(tc.msg); got != tc.name {
			t.Errorf("ErrorName(%q) = %s, want %s", tc.msg, got, tc.name)
		}
	}
}

// TestErrorLines checks which of the checker's errors on lines with
// syntax errors are left out.
func TestErrorLines(t *testing.T) {
	f := &File{Lost: &Lost{Dropped: []Span{{From: Pos{Line: 2, Col: 5}, To: Pos{Line: 2, Col: 20}}}}}
	ls := NewErrorLines(f, []Pos{{Line: 2, Col: 10}, {Line: 2, Col: 8}, {Line: 3, Col: 4}})
	for _, tc := range []struct {
		p    Pos
		hide bool
	}{
		{Pos{Line: 2, Col: 1}, false}, // before the line's first syntax error
		{Pos{Line: 2, Col: 8}, true},
		{Pos{Line: 2, Col: 12}, true},
		{Pos{Line: 2, Col: 20}, false}, // after what was left out
		{Pos{Line: 3, Col: 9}, false},  // recovery kept the line's code
		{Pos{Line: 4, Col: 1}, false},
	} {
		if got := ls.Hides(tc.p); got != tc.hide {
			t.Errorf("Hides(%v) = %v, want %v", tc.p, got, tc.hide)
		}
	}
	// Code left out from line 2 to line 3 hides all of line 2 after the
	// error.
	f = &File{Lost: &Lost{Dropped: []Span{{From: Pos{Line: 2, Col: 5}, To: Pos{Line: 3, Col: 2}}}}}
	if !NewErrorLines(f, []Pos{{Line: 2, Col: 8}}).Hides(Pos{Line: 2, Col: 40}) {
		t.Error("code left out past its line hides the errors after its syntax error")
	}
	if !NewErrorLines(nil, []Pos{{Line: 1, Col: 3}}).Hides(Pos{Line: 1, Col: 5}) {
		t.Error("a file that wasn't lowered hides the errors after its syntax errors")
	}
}
