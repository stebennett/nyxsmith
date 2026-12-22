// Command harness is the local agent orchestrator.
package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"runtime/debug"
)

func main() {
	os.Exit(run(os.Args[1:], buildVersion(), os.Stdout, os.Stderr))
}

// run executes the command and returns its exit code: 0 for success, 1 for a
// failure and 2 for incorrect usage.
func run(args []string, version string, stdout, stderr io.Writer) int {
	flags := flag.NewFlagSet("harness", flag.ContinueOnError)
	flags.SetOutput(stderr)
	showVersion := flags.Bool("version", false, "print the version and exit")
	if err := flags.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	if flags.NArg() > 0 {
		fmt.Fprintf(stderr, "harness: unexpected argument %q\n", flags.Arg(0))
		return 2
	}
	if !*showVersion {
		fmt.Fprintln(stderr, "harness: nothing to run yet; only -version is supported")
		return 2
	}
	if _, err := fmt.Fprintf(stdout, "harness %s\n", version); err != nil {
		fmt.Fprintf(stderr, "harness: print version: %v\n", err)
		return 1
	}
	return 0
}

// buildVersion returns the version that the Go toolchain stamps from Git.
func buildVersion() string {
	info, ok := debug.ReadBuildInfo()
	if !ok || info.Main.Version == "" {
		return "unknown"
	}
	return info.Main.Version
}
