package main

import (
	"fmt"
	"os"
)

func printToStderr(format string, args ...any) {
	fmt.Fprintf(os.Stderr, format+"\n", args...)
}
