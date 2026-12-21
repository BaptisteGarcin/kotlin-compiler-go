// Command metadump prints the Kotlin metadata of a directory of class
// files as text, one declaration per line, sorted, for comparing two
// builds with diff:
//
//	go run ./bench/metadump kotlinc-classes/ > a.txt
//	go run ./bench/metadump kc-classes/ > b.txt
//	diff a.txt b.txt
//
// See package internal/metadump for the format.
package main

import (
	"fmt"
	"log"
	"os"

	"github.com/barteo/kotlin-compiler-go/internal/metadump"
)

func main() {
	if len(os.Args) != 2 {
		fmt.Fprintln(os.Stderr, "usage: metadump classes-dir")
		os.Exit(2)
	}
	lines, err := metadump.Dir(os.Args[1])
	if err != nil {
		log.Fatal(err)
	}
	for _, l := range lines {
		fmt.Println(l)
	}
}
