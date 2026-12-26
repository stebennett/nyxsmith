package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/cookiejar"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/stebennett/nyxsmith/spikes/fixtures"
)

// The test binary doubles as the probe, and through it as the fake agent, so a
// test can kill the whole program.
func TestMain(m *testing.M) {
	if len(os.Args) > 1 && (os.Args[1] == fakeAgentArg || os.Args[1] == "-fixture") {
		main()
		os.Exit(0)
	}
	os.Exit(m.Run())
}

type obj = map[string]any

type program struct {
	t      *testing.T
	dir    string
	cmd    *exec.Cmd
	base   string
	csrf   string
	client *http.Client
}

func newProgram(t *testing.T) *program {
	t.Helper()
	p := &program{t: t, dir: filepath.Join(t.TempDir(), "fx")}
	if _, err := fixtures.Create(t.Context(), fixtures.Options{Dir: p.dir, Repo: "nyxsmith-fixtures/sandbox-a"}); err != nil {
		t.Fatal(err)
	}
	p.start()
	p.post("/api/v1/signin", obj{"runner": "scripted"}, 200)
	return p
}

func (p *program) start() {
	p.t.Helper()
	p.cmd = exec.Command(os.Args[0], "-fixture", p.dir)
	p.cmd.Stderr = os.Stderr
	out, err := p.cmd.StdoutPipe()
	if err != nil {
		p.t.Fatal(err)
	}
	if err := p.cmd.Start(); err != nil {
		p.t.Fatal(err)
	}
	cmd := p.cmd
	p.t.Cleanup(func() { _ = cmd.Process.Signal(os.Interrupt); _ = cmd.Wait() })
	lines := bufio.NewScanner(out)
	for lines.Scan() && !strings.HasPrefix(lines.Text(), "http://") {
	}
	link := lines.Text()
	p.base, _, _ = strings.Cut(link, "/?")
	jar, _ := cookiejar.New(nil)
	p.client = &http.Client{Jar: jar, Timeout: 20 * time.Second}
	res, err := p.client.Get(link)
	if err != nil {
		p.t.Fatal(err)
	}
	defer res.Body.Close()
	b, _ := io.ReadAll(res.Body)
	m := regexp.MustCompile(`name="csrf-token" content="([^"]+)"`).FindSubmatch(b)
	if m == nil {
		p.t.Fatalf("page = %s", b)
	}
	p.csrf = string(m[1])
}

// crash kills the probe as a power cut would: it cannot clean up.
func (p *program) crash() {
	p.t.Helper()
	if err := p.cmd.Process.Kill(); err != nil {
		p.t.Fatal(err)
	}
	_ = p.cmd.Wait() // always reports the kill
}

func (p *program) post(path string, body any, want int) map[string]any {
	p.t.Helper()
	b, _ := json.Marshal(body)
	req, _ := http.NewRequest("POST", p.base+path, bytes.NewReader(b))
	req.Header.Set("Origin", p.base)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-CSRF-Token", p.csrf)
	res, err := p.client.Do(req)
	if err != nil {
		p.t.Fatal(err)
	}
	defer res.Body.Close()
	out := map[string]any{}
	_ = json.NewDecoder(res.Body).Decode(&out)
	if res.StatusCode != want {
		p.t.Fatalf("%s = %d %v, want %d", path, res.StatusCode, out, want)
	}
	return out
}

// until reads events from the start until one has the text, and returns all of them.
func (p *program) until(want string) string {
	p.t.Helper()
	ctx, cancel := context.WithTimeout(p.t.Context(), 15*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, "GET", p.base+"/api/v1/events", nil)
	res, err := p.client.Do(req)
	if err != nil {
		p.t.Fatal(err)
	}
	defer res.Body.Close()
	var all strings.Builder
	for lines := bufio.NewScanner(res.Body); lines.Scan(); {
		all.WriteString(lines.Text() + "\n")
		if strings.Contains(lines.Text(), want) {
			return all.String()
		}
	}
	p.t.Fatalf("%s did not arrive in %s", want, all.String())
	return ""
}

func (p *program) run(role, prompt string) string {
	p.t.Helper()
	return p.post("/api/v1/runs", obj{"runner": "scripted", "role": role, "unit": "unit-1", "prompt": prompt}, 202)["run_id"].(string)
}

const planCall = `{"tool":"submit_plan","arguments":{"schema_version":1,"spec_id":"spec-1","config_id":"config-1","base_sha":"$HEAD","approach":"Fix it.",` +
	`"units":[{"id":"u","title":"t"}],"subtasks":[{"id":"s","unit_id":"u","summary":"x","depends_on":[],"paths":[],"tests":["go test ./..."]}]}}`

func TestACrashLeavesNothingRunningAndTheRunCanGoOn(t *testing.T) {
	t.Parallel()
	p := newProgram(t)
	id := p.run("implementer", "fake:detach")
	m := regexp.MustCompile(`child (\d+)`).FindStringSubmatch(p.until("child "))
	child, _ := strconv.Atoi(m[1])
	t.Cleanup(func() { _ = syscall.Kill(-child, syscall.SIGKILL) })
	saved := filepath.Join(p.dir, "state", "runs.json")
	for range 40 { // until the supervisor has seen the command
		if b, _ := os.ReadFile(saved); bytes.Contains(b, []byte(m[1])) {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	p.crash()
	if syscall.Kill(child, 0) != nil {
		t.Fatal("the command ended with the probe, so this test shows nothing")
	}
	p.start()
	if syscall.Kill(child, 0) == nil {
		t.Error("the command is still running")
	}
	p.until(`"state":"interrupted"`)
	p.post("/api/v1/runs/"+id+"/resume", obj{"prompt": "go on"}, 202)
	if got := p.until(`"state":"ready"`); !strings.Contains(got, "You asked before: fake:detach") || !strings.Contains(got, id+".2") {
		t.Errorf("events = %s", got)
	}
}

func TestAFinishedResultSurvivesACrash(t *testing.T) {
	t.Parallel()
	p := newProgram(t)
	// The crash comes after the result was accepted and before the turn ended.
	id := p.run("planner", "fake:call-hang\n"+planCall)
	p.until("accepted as outcome-1")
	p.crash()
	p.start()
	p.until(`"kind":"outcome"`)
	p.until(`"state":"completed"`)
	p.post("/api/v1/runs/"+id+"/evidence", obj{"case_id": "P0-04/04.5", "status": "PASS", "source": "SIMULATED", "observed": "x", "assertions": []string{"a"}}, 201)
	files, _ := filepath.Glob(filepath.Join(p.dir, "evidence", "*.yaml"))
	if b, err := os.ReadFile(files[0]); err != nil || !strings.Contains(string(b), "fake-runtime 1") {
		t.Errorf("the evidence does not name the agent: %s, %v", b, err)
	}
	p.post("/api/v1/runs/"+id+"/resume", obj{"prompt": "again"}, 409)
	p.post("/api/v1/runs/"+id+"/prompt", obj{"prompt": "again"}, 409)
}

func TestAQuestionSurvivesACrash(t *testing.T) {
	t.Parallel()
	p := newProgram(t)
	id := p.run("planner", `fake:call`+"\n"+`{"tool":"ask_driver","arguments":{"topic":"Bounds","question":"Exclusive?"}}`)
	p.until(`"state":"waiting"`)
	p.crash()
	p.start()
	got := p.until(`"state":"waiting"`)
	if !strings.Contains(got, "Exclusive?") {
		t.Fatalf("events = %s", got)
	}
	p.post("/api/v1/runs/"+id+"/answer", obj{"request_id": "question-1", "action": "accept", "content": obj{"answer": "fake:call\n" + planCall}}, 200)
	p.until(`"state":"completed"`)
}

func TestALostSessionIsRebuiltFromSavedPrompts(t *testing.T) {
	t.Parallel()
	p := newProgram(t)
	id := p.run("planner", "fake:long first task")
	p.until("Step 1")
	p.crash()
	sessions := filepath.Join(p.dir, "fake-agent", "sessions")
	if err := os.Rename(sessions, sessions+"-lost"); err != nil {
		t.Fatal(err)
	}
	p.start()
	p.post("/api/v1/runs/"+id+"/resume", obj{"prompt": "fake:summary go on"}, 202)
	got := p.until(`"state":"ready"`)
	b, err := os.ReadFile(filepath.Join(sessions, "fake-session-1.json"))
	if err != nil || !strings.Contains(string(b), "first task") || !strings.Contains(string(b), "go on") || !strings.Contains(got, `"kind":"recovered"`) {
		t.Errorf("the agent got %s, %v; events = %s", b, err, got)
	}
}

func TestTwoProbesCannotShareAFixture(t *testing.T) {
	t.Parallel()
	p := newProgram(t)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, os.Args[0], "-fixture", p.dir).CombinedOutput()
	if err == nil || !strings.Contains(string(out), "in use") {
		t.Errorf("a second probe: %s, %v", out, err)
	}
	if info, err := os.Stat(filepath.Join(p.dir, "state")); err != nil || info.Mode().Perm() != 0o700 {
		t.Errorf("state folder = %v, %v", info, err)
	}
}
