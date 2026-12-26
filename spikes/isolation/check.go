package isolation

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/stebennett/nyxsmith/spikes/adapters"
)

const (
	checkTimeout   = 5 * time.Minute
	maxCheckOutput = 1 << 20
)

// checkPolicy is a macOS sandbox profile. It denies everything that it does not
// name. Later rules win.
func checkPolicy(w Workspace, blocked []string) string {
	var b strings.Builder
	paths := func(rule string, all ...string) {
		for _, p := range all {
			fmt.Fprintf(&b, "(allow %s (subpath %q))\n", rule, p)
		}
	}
	b.WriteString(`(version 1)
(deny default)
(import "system.sb")
(allow process-exec process-fork)
(allow signal (target same-sandbox))
(allow sysctl-read)
(allow file-read-metadata)
(allow network-bind network-inbound (local ip "localhost:*"))
(allow network-outbound (remote ip "localhost:*"))
`)
	for _, address := range blocked { // the harness's own servers
		if _, port, err := net.SplitHostPort(address); err == nil {
			fmt.Fprintf(&b, "(deny network-outbound (remote ip \"localhost:%s\"))\n", port)
		}
	}
	paths("file-read*", append([]string{"/bin", "/usr", "/private/etc/ssl", w.Go, w.Tree, w.Git, w.Tools}, systemPaths...)...)
	paths("file-read* file-write*", w.checkDir())
	return b.String()
}

// output keeps the end of what a check prints.
type output struct {
	mu sync.Mutex
	b  []byte
}

func (o *output) Write(p []byte) (int, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.b = append(o.b, p...)
	if extra := len(o.b) - maxCheckOutput; extra > 0 {
		o.b = bytes.Clone(o.b[extra:])
	}
	return len(p), nil
}

func (o *output) String() string {
	o.mu.Lock()
	defer o.mu.Unlock()
	return string(o.b)
}

// RunCheck runs a project check in a sandbox of the harness's own, because an
// agent's sandbox does not let commands open a local port. The check can read
// the unit's source and use local ports, except those of the blocked addresses.
// It returns the exit code, or an error if the check could not finish.
func RunCheck(ctx context.Context, w Workspace, blocked []string, args ...string) (int, string, error) {
	ctx, cancel := context.WithTimeout(ctx, checkTimeout)
	defer cancel()
	cmd := exec.Command("/usr/bin/sandbox-exec", append([]string{"-p", checkPolicy(w, blocked)}, args...)...)
	files := w
	files.Scratch = w.checkDir()
	cmd.Env = []string{"PATH=" + filepath.Join(w.Go, "bin") + ":/usr/bin:/bin", "HOME=" + files.Scratch, "LC_ALL=en_US.UTF-8",
		"GOPATH=" + filepath.Join(files.Scratch, "go"), "GOPROXY=off"}
	for name, value := range files.Env() {
		cmd.Env = append(cmd.Env, name+"="+value)
	}
	var out output
	cmd.Dir, cmd.Stdout, cmd.Stderr, cmd.WaitDelay = w.Tree, &out, &out, time.Second
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := cmd.Start(); err != nil {
		return 0, "", err
	}
	end := adapters.Follow(cmd.Process.Pid)
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	var err error
	select {
	case err = <-done:
		end()
	case <-ctx.Done():
		end()
		<-done
		return 0, out.String(), ctx.Err()
	}
	var exit *exec.ExitError
	if errors.As(err, &exit) && exit.ExitCode() > 0 {
		return exit.ExitCode(), out.String(), nil
	}
	return 0, out.String(), err
}

// Tests runs the project's Go tests on a unit.
func Tests(ctx context.Context, w Workspace, blocked []string) (int, string, error) {
	return RunCheck(ctx, w, blocked, filepath.Join(w.Go, "bin", "go"), "test", "-count=1", "./...")
}
