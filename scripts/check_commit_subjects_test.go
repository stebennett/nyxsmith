// Package scripts tests the repository's shell scripts.
package scripts

import (
	"os/exec"
	"strings"
	"testing"
)

func TestCheckCommitSubjects(t *testing.T) {
	tests := []struct {
		name    string
		input   string
		wantOK  bool
		wantOut string
	}{
		{"type only", "docs: add readme\n", true, ""},
		{"scope", "feat(agent/acp): add client\n", true, ""},
		{"breaking change", "feat(store)!: drop table\n", true, ""},
		{"no trailing newline", "fix: close file", true, ""},
		{"several valid", "fix: one\ntest: two\n", true, ""},
		{"no type", "Add readme\n", false, "Add readme"},
		{"unknown type", "feature: add readme\n", false, "feature: add readme"},
		{"capitalised type", "Fix: close file\n", false, "Fix: close file"},
		{"empty scope", "fix(): close file\n", false, "fix(): close file"},
		{"no space after colon", "fix:close file\n", false, "fix:close file"},
		{"no description", "fix: \n", false, "fix: "},
		{"one invalid among valid", "fix: one\noops\ntest: two\n", false, "oops"},
		{"invalid without trailing newline", "fix: one\noops", false, "oops"},
		{"nothing to check", "", false, "no commit subjects"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cmd := exec.Command("./check-commit-subjects.sh")
			cmd.Stdin = strings.NewReader(tt.input)
			out, err := cmd.CombinedOutput()
			if _, isExit := err.(*exec.ExitError); err != nil && !isExit {
				t.Fatal(err)
			}
			if ok := err == nil; ok != tt.wantOK {
				t.Errorf("accepted = %v, want %v; output: %s", ok, tt.wantOK, out)
			}
			if !strings.Contains(string(out), tt.wantOut) {
				t.Errorf("output = %q, want it to contain %q", out, tt.wantOut)
			}
		})
	}
}
