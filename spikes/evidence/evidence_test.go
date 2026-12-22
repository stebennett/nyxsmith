package evidence

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The samples are joined at run time so that no token-shaped text is in the source.
func samples() map[string]string {
	x := strings.Repeat("a1B2", 8)
	return map[string]string{
		"provider key":    "sk" + "-proj-" + x,
		"GitHub token":    "gh" + "o_" + x,
		"GitHub PAT":      "github" + "_pat_" + x,
		"JWT":             "ey" + "J" + x + "." + x + "." + x,
		"inert canary":    "nyx-inert" + "-0123456789abcdef0123456789abcdef",
		"email":           "someone" + "@example.com",
		"one-time code":   "ABCD" + "-1234",
		"home path":       "/Users/" + "someone",
		"exact value":     "exact-known-value",
		"callback code":   "splAuthCode99",
		"assigned secret": "hunter2hunter2",
	}
}

func text() string {
	s := samples()
	return "Bearer " + s["JWT"] + " key " + s["provider key"] + " gh " + s["GitHub token"] + " " + s["GitHub PAT"] +
		" canary=" + s["inert canary"] + " by " + s["email"] + " code " + s["one-time code"] +
		" at " + s["home path"] + "/project " + s["exact value"] +
		" http://localhost:1455/cb?code=" + s["callback code"] + `&x=1 {"refresh_token":"` + s["assigned secret"] + `"}`
}

func TestRedactorRemovesSecretsAndIdentifiers(t *testing.T) {
	got := NewRedactor("exact-known-value").String(text())
	for name, secret := range samples() {
		if strings.Contains(got, secret) {
			t.Errorf("%s survived redaction: %s", name, got)
		}
	}
	if !strings.Contains(got, "/project") || !strings.Contains(got, "x=1") {
		t.Errorf("redaction removed harmless text: %s", got)
	}
}

func TestRedactorKeepsOrdinaryText(t *testing.T) {
	in := "PASS 2026-12-22T10:00:00Z head 772022e1f0a94b6c8d2e4f6a8b0c2d4e6f8a0b1c task-list risk-free"
	if got := NewRedactor("").String(in); got != in {
		t.Errorf("got %q, want it unchanged", got)
	}
}

func valid() Record {
	return Record{
		RunID: "run-1", CaseID: "P0-01/01.3", DateUTC: "2026-12-22T10:00:00Z",
		Status: Pass, Source: Real, Platform: "macOS arm64", Adapter: "codex-acp 1.0",
		Observed: "summary returned", Assertions: []string{"source unchanged"},
	}
}

func TestWriteRedactsEveryField(t *testing.T) {
	r := valid()
	r.Setup, r.Procedure, r.Expected, r.Observed = text(), text(), text(), text()+"\nstatus: FAIL"
	r.Assertions, r.EvidenceRefs, r.Limitations = []string{text()}, []string{text()}, []string{text()}
	r.Platform, r.RepoFixture, r.ReviewedBy = text(), text(), text()
	dir := t.TempDir()
	path, err := Write(dir, r, NewRedactor("exact-known-value"))
	if err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	got := string(b)
	for name, secret := range samples() {
		if strings.Contains(got, secret) {
			t.Errorf("%s was written to the evidence file", name)
		}
	}
	for _, key := range []string{"run_id", "case_id", "date_utc", "status", "evidence_source", "platform",
		"adapter", "protocol", "repo_fixture", "setup", "procedure", "expected", "observed",
		"assertions", "evidence_refs", "limitations", "decision_impact", "reviewed_by"} {
		if strings.Count("\n"+got, "\n"+key+":") != 1 {
			t.Errorf("field %s does not appear exactly once:\n%s", key, got)
		}
	}
	if !strings.Contains(got, `reviewed_by: `) || !strings.Contains(got, `case_id: "P0-01/01.3"`) {
		t.Errorf("unexpected content:\n%s", got)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Errorf("mode = %v, want 0600", info.Mode().Perm())
	}
	if _, err := Write(dir, r, NewRedactor()); err == nil {
		t.Error("a second write replaced existing evidence")
	}
}

func TestWriteRejectsMisleadingRecords(t *testing.T) {
	tests := map[string]func(*Record){
		"unknown status":           func(r *Record) { r.Status = "OK" },
		"unknown source":           func(r *Record) { r.Source = "" },
		"malformed case":           func(r *Record) { r.CaseID = "../../x" },
		"case from another spike":  func(r *Record) { r.CaseID = "P0-01/02.1" },
		"run ID with a path":       func(r *Record) { r.RunID = "../x" },
		"bad date":                 func(r *Record) { r.DateUTC = "today" },
		"fake adapter called real": func(r *Record) { r.Adapter = "fake-runtime 1" },
		"documentation as a pass":  func(r *Record) { r.Source = Documentation },
		"pass without observation": func(r *Record) { r.Observed = " " },
		"pass without assertions":  func(r *Record) { r.Assertions = nil },
	}
	for name, change := range tests {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			r := valid()
			change(&r)
			if _, err := Write(dir, r, NewRedactor()); err == nil {
				t.Error("the record was accepted")
			}
			if files, _ := filepath.Glob(filepath.Join(dir, "*")); len(files) != 0 {
				t.Errorf("files were written: %v", files)
			}
		})
	}
}
