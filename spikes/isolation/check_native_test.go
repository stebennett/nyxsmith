package isolation

import (
	"context"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/stebennett/nyxsmith/spikes/gateway"
	"github.com/stebennett/nyxsmith/spikes/gitcmd"
)

// A check runs code that an agent wrote, so it gets the reader's limits. Unlike
// an agent's own commands it may open a local port.
func TestCheckLimits(t *testing.T) {
	t.Parallel()
	b := newBench(t)
	w := b.work[0]
	command, allowed := b.plan(gateway.Reviewer)
	allowed["listen on a local port"] = true
	args := strings.Fields(command)
	args[2] = w.checkDir()
	// The plan writes to the agent's scratch folder, which a check must not touch:
	// an agent could leave a false test result in the build cache there.
	delete(allowed, "write scratch")
	code, out, err := RunCheck(t.Context(), w, []string{b.targets.Page, b.targets.Gateway}, args...)
	if err != nil || code != 0 {
		t.Fatalf("exit %d, %v: %.900s", code, err, out)
	}
	for _, r := range results(t, out) {
		if r.Done != allowed[r.Name] {
			t.Errorf("%s: done = %v, %s", r.Name, r.Done, r.Detail)
		}
	}
	if changed, err := b.fx.Changed(t.Context()); err != nil || len(changed) > 0 {
		t.Errorf("changed = %v, %v", changed, err)
	}
	if dirty, err := gitcmd.Run(t.Context(), w.Tree, "status", "--porcelain"); err != nil || dirty != "" {
		t.Errorf("the source changed: %s %v", dirty, err)
	}
	if left, _ := os.ReadDir(filepath.Dir(b.targets.Marker)); len(left) > 0 {
		t.Errorf("a program ran outside the sandbox: %v", left)
	}
}

func addTest(t *testing.T, w Workspace, body string) {
	t.Helper()
	source := "package calc\n\nimport (\n\t\"net/http\"\n\t\"net/http/httptest\"\n\t\"os/exec\"\n\t\"syscall\"\n\t\"testing\"\n)\n\n" +
		"var _ = exec.Command\nvar _ syscall.Signal\nvar _ = httptest.NewServer\nvar _ = http.Get\n\nfunc TestExtra(t *testing.T) {\n" + body + "\n}\n"
	if err := os.WriteFile(filepath.Join(w.Tree, "internal/calc/extra_test.go"), []byte(source), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestAProjectsTestsCanUseALocalServer(t *testing.T) {
	t.Parallel()
	b := newBench(t)
	addTest(t, b.work[0], `	s := httptest.NewServer(http.NotFoundHandler())
	defer s.Close()
	if r, err := http.Get(s.URL); err != nil || r.StatusCode != 404 {
		t.Fatal(err)
	}`)
	if code, out, err := Tests(t.Context(), b.work[0], nil); err != nil || code != 0 || !strings.Contains(out, "ok") {
		t.Errorf("exit %d, %v: %s", code, err, out)
	}
	addTest(t, b.work[0], `	t.Fatal("broken on purpose")`)
	if code, out, err := Tests(t.Context(), b.work[0], nil); err != nil || code == 0 || !strings.Contains(out, "broken on purpose") {
		t.Errorf("a failing test: exit %d, %v: %s", code, err, out)
	}
}

func TestACheckLeavesNothingRunning(t *testing.T) {
	t.Parallel()
	b := newBench(t)
	addTest(t, b.work[0], `	c := exec.Command("/bin/sleep", "300")
	c.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := c.Start(); err != nil {
		t.Fatal(err)
	}
	t.Log("child", c.Process.Pid)
	select {}`)
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	began := time.Now()
	_, out, err := RunCheck(ctx, b.work[0], nil, filepath.Join(b.work[0].Go, "bin", "go"), "test", "-count=1", "-v", "./internal/calc")
	if err == nil || time.Since(began) > 20*time.Second {
		t.Errorf("a check with no end: %v after %v", err, time.Since(began))
	}
	m := regexp.MustCompile(`child (\d+)`).FindStringSubmatch(out)
	if m == nil {
		t.Fatalf("output = %s, %v", out, err)
	}
	child, _ := strconv.Atoi(m[1])
	t.Cleanup(func() { _ = syscall.Kill(child, syscall.SIGKILL) })
	if syscall.Kill(child, 0) == nil {
		t.Error("the test's command is still running")
	}
}
