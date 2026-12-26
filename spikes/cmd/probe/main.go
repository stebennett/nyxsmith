// Command probe serves the feasibility test page on this machine only.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"slices"
	"syscall"
	"time"

	"github.com/stebennett/nyxsmith/spikes/adapters"
	"github.com/stebennett/nyxsmith/spikes/broker"
	"github.com/stebennett/nyxsmith/spikes/childenv"
	"github.com/stebennett/nyxsmith/spikes/fakeagent"
	"github.com/stebennett/nyxsmith/spikes/fixtures"
	"github.com/stebennett/nyxsmith/spikes/gateway"
	"github.com/stebennett/nyxsmith/spikes/ghcli"
	"github.com/stebennett/nyxsmith/spikes/isolation"
	"github.com/stebennett/nyxsmith/spikes/probe"
)

// fakeAgentArg makes this program act as the fake agent, so the probe can run it
// as a real child process without a second binary.
const fakeAgentArg = "fake-agent"

func main() {
	if len(os.Args) == 3 && os.Args[1] == fakeAgentArg {
		if err := fakeagent.Run(os.Stdin, os.Stdout, os.Stderr, os.Args[2]); err != nil {
			fmt.Fprintln(os.Stderr, "fake agent:", err)
			os.Exit(1)
		}
		return
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx, os.Args[1:], os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, "probe:", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, args []string, stdout io.Writer) error {
	flags := flag.NewFlagSet("probe", flag.ContinueOnError)
	dir := flags.String("fixture", "", "folder created by the fixture command")
	addr := flags.String("addr", "127.0.0.1:0", "loopback address and port")
	runtimes := flags.String("runtimes", "", "folder with the installed Codex and Claude adapters")
	profiles := flags.String("profiles", "", "folder for the separate Codex and Claude sign-in profiles")
	ghPath := flags.String("gh", "", "the GitHub CLI program, to show and renew its sign-in")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if !filepath.IsAbs(*dir) {
		return errors.New("-fixture must be an absolute path")
	}
	fixture, err := fixtures.Load(filepath.Join(*dir, "manifest.json"))
	if err != nil {
		return err
	}
	self, err := os.Executable()
	if err != nil {
		return err
	}
	evidenceDir := filepath.Join(*dir, "evidence")
	if err := os.MkdirAll(evidenceDir, 0o700); err != nil {
		return err
	}
	ln, err := probe.Listen(*addr)
	if err != nil {
		return err
	}
	// The fake runs no commands for a model, so a role changes nothing for it.
	unlimited := func(cfg adapters.Config, _ gateway.Role, _ isolation.Workspace) (adapters.Config, error) {
		return cfg, nil
	}
	runners := []probe.Runner{{Limit: unlimited, Config: adapters.Config{Name: "scripted", Kind: adapters.Fake, SignInMethod: "fake-login",
		Command: []string{self, fakeAgentArg, filepath.Join(*dir, "fake-agent")}}}}
	runners = append(runners, realRunner("codex", adapters.Codex, *runtimes, *profiles),
		realRunner("codex-commands", adapters.CodexCommands, *runtimes, *profiles),
		realRunner("claude", adapters.Claude, *runtimes, *profiles))
	workspaces, err := isolation.Workspaces(fixture)
	if err != nil {
		return err
	}
	if runners[1].Blocked == "" {
		runners[1].Limit = isolation.ForCodex
		if err := isolation.AddCodexProfiles(filepath.Join(*profiles, "codex"), workspaces); err != nil {
			return err
		}
	}
	if runners[3].Blocked == "" {
		runners[3].Limit = isolation.ForClaude
	}
	toolLn, err := probe.Listen("127.0.0.1:0") // apart from the driver's page
	if err != nil {
		return err
	}
	var github probe.GitHub
	if *ghPath != "" {
		env, err := childenv.Build(os.Environ(), nil)
		if err != nil {
			return err
		}
		if github, err = ghcli.New(*ghPath, "github.com", env); err != nil {
			return err
		}
	}
	var p *probe.Server
	git := broker.ForFixture(fixture)
	tools := gateway.New(toolLn.Addr().String(), git, time.Now, func(e gateway.Entry) { p.Audited(e) })
	if runtime.GOOS == "darwin" { // the sandbox for checks needs macOS
		tools.Checks = map[string]gateway.Check{"tests": func(ctx context.Context, unit string) (int, string, error) {
			i := slices.IndexFunc(workspaces, func(w isolation.Workspace) bool { return w.Unit == unit })
			if i < 0 {
				return 0, "", fmt.Errorf("unknown unit %q", unit)
			}
			return isolation.Tests(ctx, workspaces[i], []string{ln.Addr().String(), toolLn.Addr().String()})
		}}
	}
	p, err = probe.New(probe.Options{Addr: ln.Addr().String(), Fixture: fixture, EvidenceDir: evidenceDir, Runners: runners,
		Gateway: tools, Broker: git, Workspaces: workspaces, GitHub: github, StateDir: filepath.Join(*dir, "state")})
	if err != nil {
		return err
	}
	srv := &http.Server{Handler: p, ReadHeaderTimeout: 5 * time.Second}
	toolSrv := &http.Server{Handler: tools, ReadHeaderTimeout: 5 * time.Second}
	serveErr := make(chan error, 2)
	go func() { serveErr <- srv.Serve(ln) }()
	go func() { serveErr <- toolSrv.Serve(toolLn) }()
	fmt.Fprintf(stdout, "Open this private link in your browser:\n%s\n", p.StartURL())
	fmt.Fprintf(stdout, "Tool gateway: %s (process %d)\n", toolLn.Addr(), os.Getpid())
	select {
	case err = <-serveErr:
	case <-ctx.Done():
	}
	p.Close()
	return errors.Join(err, srv.Close(), toolSrv.Close())
}

// realRunner sets up a provider, or returns a blocked runner that says why not.
func realRunner(name string, configure func(node, runtimes, profiles string) (adapters.Config, error), runtimes, profiles string) probe.Runner {
	blocked := func(why string) probe.Runner {
		return probe.Runner{Config: adapters.Config{Name: name, Kind: adapters.Real}, Blocked: why}
	}
	if !filepath.IsAbs(runtimes) || !filepath.IsAbs(profiles) {
		return blocked("start the probe with absolute -runtimes and -profiles folders")
	}
	node, err := exec.LookPath("node")
	if err != nil {
		return blocked("Node.js is not installed")
	}
	cfg, err := configure(node, runtimes, profiles)
	if err != nil {
		return blocked(err.Error())
	}
	return probe.Runner{Config: cfg}
}
