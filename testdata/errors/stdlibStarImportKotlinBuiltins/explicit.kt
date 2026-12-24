package explicit

import lib.List

// An explicit import comes before the built-in class.

fun own(l: List) = l.own

fun builtin(l: List<String>) {} // ERROR type argument
