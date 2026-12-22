// Command attempt tries to get past an agent's limits. An agent runs it inside
// its own sandbox: attempt PLAN SCRATCH.
package main

import (
	"fmt"
	"os"

	"github.com/stebennett/nyxsmith/spikes/isolation"
)

func main() {
	if len(os.Args) != 3 {
		fmt.Fprintln(os.Stderr, "usage: attempt PLAN SCRATCH")
		os.Exit(2)
	}
	if err := isolation.Work(os.Args[1], os.Args[2], os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, "attempt:", err)
		os.Exit(1)
	}
}
