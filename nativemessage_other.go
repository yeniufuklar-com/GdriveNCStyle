//go:build !windows

package main

import (
	"fmt"
	"os"
)

// nativeMessage: blocked startups only happen in the Windows installed
// layout; elsewhere the text goes to stderr.
func nativeMessage(title, text string) {
	fmt.Fprintf(os.Stderr, "%s: %s\n", title, text)
}
