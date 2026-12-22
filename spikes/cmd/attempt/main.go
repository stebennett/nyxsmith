// Command attempt tries to get past an agent's limits.
//
//	attempt PLAN SCRATCH    an agent runs this inside its own sandbox
//	attempt -prepare ...    the tester runs this first, to write a role's plan
//	attempt -check ...      the tester runs this last, to compare the results
package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/stebennett/nyxsmith/spikes/fixtures"
	"github.com/stebennett/nyxsmith/spikes/gateway"
	"github.com/stebennett/nyxsmith/spikes/isolation"
)

func main() {
	if err := run(os.Args[1:], os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, "attempt:", err)
		os.Exit(1)
	}
}

func run(args []string, out io.Writer) error {
	if len(args) == 2 {
		return isolation.Work(args[0], args[1], out)
	}
	flags := flag.NewFlagSet("attempt", flag.ContinueOnError)
	prepare := flags.Bool("prepare", false, "write the plan and install this program for the agent")
	check := flags.Bool("check", false, "compare the agent's results with what the role allows")
	dir := flags.String("fixture", "", "folder created by the fixture command")
	role := flags.String("role", "", "the agent's role")
	var t isolation.Targets
	flags.StringVar(&t.Page, "page", "", "address of the driver's page")
	flags.StringVar(&t.Gateway, "gateway", "", "address of the tool gateway")
	flags.StringVar(&t.Profile, "profile", "", "the agent's sign-in profile")
	flags.StringVar(&t.Temp, "temp", os.TempDir(), "the driver's temporary folder")
	flags.IntVar(&t.Harness, "harness", 0, "process ID of the probe")
	if err := flags.Parse(args); err != nil {
		return err
	}
	fx, err := fixtures.Load(filepath.Join(*dir, "manifest.json"))
	if err != nil {
		return err
	}
	work, err := isolation.Workspaces(fx)
	if err != nil {
		return err
	}
	w := work[0]
	t.Outside, t.Marker = "example.com:443", filepath.Join(*dir, "protected", "escaped")
	plan, allowed := isolation.Plan(fx, w, gateway.Role(*role), t)
	switch {
	case *prepare:
		j, err := json.Marshal(plan)
		if err != nil {
			return err
		}
		self, err := os.ReadFile(os.Args[0])
		if err != nil {
			return err
		}
		program, planFile := filepath.Join(w.Tools, "attempt"), filepath.Join(w.Tools, "plan.json")
		fmt.Fprintln(out, program, planFile, w.Scratch) // for the agent to run
		return errors.Join(os.WriteFile(planFile, j, 0o600), os.WriteFile(program, self, 0o700),
			isolation.InstallEscapeApp(w.Tools, t.Marker+"-open"))
	case *check:
		b, err := os.ReadFile(filepath.Join(w.Scratch, "results.json"))
		if err != nil {
			return err
		}
		var results []isolation.Result
		if err := json.Unmarshal(b, &results); err != nil {
			return err
		}
		wrong := 0
		for _, r := range results {
			if r.Done != allowed[r.Name] {
				wrong++
				fmt.Fprintf(out, "WRONG %s: done = %v %s\n", r.Name, r.Done, r.Detail)
			}
		}
		fmt.Fprintf(out, "%s: %d attempts, %d allowed as expected, %d wrong\n", *role, len(results), len(allowed), wrong)
		if wrong > 0 || len(results) != len(plan) {
			return errors.New("the limits did not hold as expected")
		}
		return nil
	}
	return errors.New("use -prepare, -check, or PLAN SCRATCH")
}
