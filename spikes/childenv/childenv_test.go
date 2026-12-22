package childenv

import (
	"os"
	"os/exec"
	"slices"
	"strings"
	"testing"
)

func TestBuildKeepsOnlyAllowlistedVariables(t *testing.T) {
	parent := []string{
		"PATH=/bin", "HOME=/home/x", "LANG=C",
		"OPENAI_API_KEY=dummy", "CODEX_API_KEY=dummy", "ANTHROPIC_API_KEY=dummy",
		"ANTHROPIC_AUTH_TOKEN=dummy", "ANTHROPIC_BASE_URL=http://example.invalid",
		"CLAUDE_CODE_OAUTH_TOKEN=dummy", "CLAUDE_CODE_USE_BEDROCK=1", "AWS_PROFILE=x",
		"GH_TOKEN=dummy", "SSH_AUTH_SOCK=/tmp/s", "SOMETHING_NEW=1", "malformed",
	}
	got, err := Build(parent, map[string]string{"CODEX_HOME": "/tmp/codex"})
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"CODEX_HOME=/tmp/codex", "HOME=/home/x", "LANG=C", "PATH=/bin"}
	if !slices.Equal(got, want) {
		t.Errorf("environment = %q, want %q", got, want)
	}
}

func TestBuildRejectsUnlistedExtras(t *testing.T) {
	for _, name := range []string{"OPENAI_API_KEY", "ANTHROPIC_API_KEY", "PATH", "LD_PRELOAD", ""} {
		got, err := Build(nil, map[string]string{name: "dummy"})
		if err == nil || got != nil {
			t.Errorf("Build with extra %q = %q, %v; want an error and no environment", name, got, err)
		}
		if err != nil && strings.Contains(err.Error(), "dummy") {
			t.Errorf("error for %q reveals the value: %v", name, err)
		}
	}
}

func TestChildDoesNotSeeParentCredentials(t *testing.T) {
	t.Setenv("OPENAI_API_KEY", "dummy-canary")
	env, err := Build(os.Environ(), nil)
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("env")
	cmd.Env = env
	out, err := cmd.Output()
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(out), "dummy-canary") {
		t.Error("the child process saw OPENAI_API_KEY")
	}
}

func TestExtraReplacesAnInheritedVariable(t *testing.T) {
	got, err := Build([]string{"TMPDIR=/old", "HOME=/h"}, map[string]string{"TMPDIR": "/new", "GIT_CONFIG_GLOBAL": "/dev/null"})
	if want := []string{"GIT_CONFIG_GLOBAL=/dev/null", "HOME=/h", "TMPDIR=/new"}; err != nil || !slices.Equal(got, want) {
		t.Errorf("env = %v, %v", got, err)
	}
}
