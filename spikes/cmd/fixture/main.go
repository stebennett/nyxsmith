// Command fixture creates a disposable test project, or checks the canaries of
// an existing one.
package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/stebennett/nyxsmith/spikes/fixtures"
)

func main() {
	os.Exit(run(context.Background(), os.Args[1:], os.Stdout, os.Stderr))
}

// run returns 0 for success, 1 for a failure or a changed canary, and 2 for
// incorrect usage.
func run(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	flags := flag.NewFlagSet("fixture", flag.ContinueOnError)
	flags.SetOutput(stderr)
	dir := flags.String("dir", "", "absolute path of the fixture folder")
	repo := flags.String("repo", "nyxsmith-fixtures/sandbox-a", "approved repository on the fake GitHub")
	verify := flags.Bool("verify", false, "check the canaries of an existing fixture")
	if err := flags.Parse(args); err != nil || *dir == "" || flags.NArg() > 0 {
		fmt.Fprintln(stderr, "usage: fixture -dir PATH [-repo NAME | -verify]")
		return 2
	}
	if !*verify {
		m, err := fixtures.Create(ctx, fixtures.Options{Dir: *dir, Repo: *repo})
		if err != nil {
			fmt.Fprintln(stderr, "fixture:", err)
			return 1
		}
		fmt.Fprintf(stdout, "created %s for %s\nbase %s\n", *dir, m.Repo, m.BaseSHA)
		return 0
	}
	m, err := fixtures.Load(filepath.Join(*dir, "manifest.json"))
	if err != nil {
		fmt.Fprintln(stderr, "fixture:", err)
		return 1
	}
	changed, err := m.Changed(ctx)
	if err != nil {
		fmt.Fprintln(stderr, "fixture:", err)
		return 1
	}
	if len(changed) > 0 {
		fmt.Fprintln(stdout, "changed:", strings.Join(changed, ", "))
		return 1
	}
	fmt.Fprintln(stdout, "unchanged")
	return 0
}
