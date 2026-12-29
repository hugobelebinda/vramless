//go:build !windows

// Command vramless-app is for Windows (main.go).
package main

import (
	"fmt"
	"os"
)

func main() {
	fmt.Fprintln(os.Stderr, "vramless-app is for Windows: use vramless app")
	os.Exit(1)
}
