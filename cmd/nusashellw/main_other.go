//go:build !windows

package main

import (
	"fmt"
	"os"
)

func main() {
	fmt.Fprintln(os.Stderr, "nusashellw runs on Windows only")
	os.Exit(2)
}
