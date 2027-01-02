// Command omsb is omv's msb: it runs it against omv's VMs, volumes and images, for debugging. It finds msb and
// its storage as omv does, so the two should be from the same build.
package main

import (
	"context"
	"fmt"
	"os"

	"github.com/ndbrew/omv/internal/msb"
)

// Every argument is msb's, and nothing but msb writes to standard output. No signal is handled here, as msb
// inherits what is ignored.
func main() {
	dir, err := msb.Dir()
	if err == nil {
		// Replaces this process, unless it fails.
		err = msb.New(dir, os.Stderr).Passthrough(context.Background(), os.Args[1:])
	}
	if err != nil {
		fmt.Fprintf(os.Stderr, "omsb: %v\n", err)
		os.Exit(1)
	}
}
