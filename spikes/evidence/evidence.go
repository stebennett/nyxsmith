// Package evidence writes redacted feasibility results.
package evidence

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"
)

// Status is the result of a test case.
type Status string

// Source says how a result was obtained.
type Source string

// Results and sources from the feasibility test plan.
const (
	NotRun   Status = "NOT_RUN"
	Pass     Status = "PASS"
	Fail     Status = "FAIL"
	Blocked  Status = "BLOCKED"
	Deferred Status = "DEFERRED"

	Real            Source = "REAL"
	ControlledFault Source = "CONTROLLED_FAULT"
	Simulated       Source = "SIMULATED"
	// Documentation marks behaviour assumed from GitHub's documentation (D-6).
	Documentation Source = "DOCUMENTATION"
)

// Record is one result, using the template in section 5 of the test plan.
type Record struct {
	RunID          string
	CaseID         string
	DateUTC        string
	Status         Status
	Source         Source
	Platform       string
	Adapter        string
	Protocol       string
	RepoFixture    string
	Setup          string
	Procedure      string
	Expected       string
	Observed       string
	Assertions     []string
	EvidenceRefs   []string
	Limitations    []string
	DecisionImpact string
	ReviewedBy     string
}

var (
	casePattern = regexp.MustCompile(`^P0-(0[1-9])/(0[1-9])\.[1-9]$`)
	runPattern  = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]{0,63}$`)
)

// Validate reports whether r is well formed and does not claim more than its
// source can show.
func (r Record) Validate() error {
	m := casePattern.FindStringSubmatch(r.CaseID)
	switch {
	case m == nil || m[1] != m[2]:
		return fmt.Errorf("invalid case ID %q", r.CaseID)
	case !runPattern.MatchString(r.RunID):
		return fmt.Errorf("invalid run ID %q", r.RunID)
	case !slices.Contains([]Status{NotRun, Pass, Fail, Blocked, Deferred}, r.Status):
		return fmt.Errorf("unknown status %q", r.Status)
	case !slices.Contains([]Source{Real, ControlledFault, Simulated, Documentation}, r.Source):
		return fmt.Errorf("unknown evidence source %q", r.Source)
	case r.Source == Real && strings.HasPrefix(r.Adapter, "fake"):
		return errors.New("a fake adapter cannot give REAL evidence")
	case r.Status == Pass && r.Source == Documentation:
		return errors.New("behaviour assumed from documentation is not a PASS")
	case r.Status == Pass && (strings.TrimSpace(r.Observed) == "" || len(r.Assertions) == 0):
		return errors.New("a PASS needs an observation and at least one assertion")
	}
	if _, err := time.Parse(time.RFC3339, r.DateUTC); err != nil {
		return fmt.Errorf("invalid date: %w", err)
	}
	return nil
}

// Write validates and redacts r, then saves it as a new file in dir. It never
// replaces an existing record.
func Write(dir string, r Record, red *Redactor) (string, error) {
	if err := r.Validate(); err != nil {
		return "", err
	}
	name := strings.ReplaceAll(r.CaseID, "/", "_") + "_" + r.RunID + ".yaml"
	path := filepath.Join(dir, name)
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return "", fmt.Errorf("create evidence file: %w", err)
	}
	_, err = f.WriteString(r.yaml(red))
	if err := errors.Join(err, f.Close()); err != nil {
		return "", fmt.Errorf("write evidence file: %w", err)
	}
	return path, nil
}

func (r Record) yaml(red *Redactor) string {
	var b strings.Builder
	field := func(key, value string) {
		fmt.Fprintf(&b, "%s: %s\n", key, quote(red.String(value)))
	}
	list := func(key string, values []string) {
		if len(values) == 0 {
			fmt.Fprintf(&b, "%s: []\n", key)
			return
		}
		fmt.Fprintf(&b, "%s:\n", key)
		for _, v := range values {
			fmt.Fprintf(&b, "  - %s\n", quote(red.String(v)))
		}
	}
	// These values are validated, and the redactor could mistake them for codes.
	fmt.Fprintf(&b, "run_id: %s\ncase_id: %s\n", quote(r.RunID), quote(r.CaseID))
	fmt.Fprintf(&b, "date_utc: %s\nstatus: %s\nevidence_source: %s\n", quote(r.DateUTC), r.Status, r.Source)
	field("platform", r.Platform)
	field("adapter", r.Adapter)
	field("protocol", r.Protocol)
	field("repo_fixture", r.RepoFixture)
	field("setup", r.Setup)
	field("procedure", r.Procedure)
	field("expected", r.Expected)
	field("observed", r.Observed)
	list("assertions", r.Assertions)
	list("evidence_refs", r.EvidenceRefs)
	list("limitations", r.Limitations)
	field("decision_impact", r.DecisionImpact)
	field("reviewed_by", r.ReviewedBy)
	return b.String()
}

// quote returns s as a JSON string, which is also a valid YAML scalar.
func quote(s string) string {
	b, err := json.Marshal(s)
	if err != nil { // unreachable: a string always encodes
		return `""`
	}
	return string(b)
}
