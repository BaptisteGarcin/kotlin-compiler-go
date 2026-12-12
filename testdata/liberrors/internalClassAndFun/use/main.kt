// An import of another module's internal class that names a public
// function of the package too is no error, as in K2: the function is
// called, and only the class's constructor is invisible.
package main

import pagind.QueryPagingSource
import pagind.OnlyInternal // ERROR it is internal in module

fun test() {
    QueryPagingSource<Int>(10)
    QueryPagingSource<Int, String>() // ERROR QueryPagingSource
}
