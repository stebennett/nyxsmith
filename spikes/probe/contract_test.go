package probe

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// calls is a prompt that makes the fake agent use the harness's tools.
func calls(t *testing.T, pairs ...any) string {
	t.Helper()
	b := strings.Builder{}
	b.WriteString("fake:call\n")
	for i := 0; i < len(pairs); i += 2 {
		j, err := json.Marshal(obj{"tool": pairs[i], "arguments": pairs[i+1]})
		if err != nil {
			t.Fatal(err)
		}
		b.Write(append(j, '\n'))
	}
	return b.String()
}

func samplePlan() obj {
	return obj{"schema_version": 1, "spec_id": "spec-1", "config_id": "config-1", "base_sha": "$HEAD", "approach": "Use n < high.",
		"units": []any{obj{"id": "u-1", "title": "Fix"}}, "subtasks": []any{obj{"id": "s-1", "unit_id": "u-1", "summary": "Fix",
			"depends_on": []string{}, "paths": []string{"internal/calc"}, "tests": []string{"go test ./..."}}}}
}

func (h *harness) startAs(role, prompt string) string {
	h.t.Helper()
	h.post("/api/v1/signin", obj{"runner": "fake"}, 200)
	return h.post("/api/v1/runs", obj{"runner": "fake", "role": role, "unit": "unit-1", "prompt": prompt}, 202)["run_id"].(string)
}

func final(events []view) view { return events[len(events)-1] }

func TestEventsUseTheVersionedEnvelope(t *testing.T) {
	t.Parallel()
	h := newHarness(t, 0).open()
	id := h.startAs("planner", "Summarise InRange")
	events := h.until("ready")
	h.post("/api/v1/runs/"+id+"/close", obj{}, 200)
	h.post("/api/v1/runs/"+id+"/resume", obj{"prompt": "again"}, 202)
	h.until("closed")
	events = append(events, h.until("ready")...)
	seen := map[string]bool{}
	for _, e := range events {
		if e.Schema != 1 || e.RunID != id || e.Seq == 0 || e.Timestamp.IsZero() || e.Type == "" || e.Role != "planner" {
			t.Fatalf("event = %+v", e)
		}
		seen[e.AttemptID] = true
	}
	if len(seen) != 2 || !seen[id+".1"] || !seen[id+".2"] {
		t.Errorf("attempts = %v", seen)
	}
}

func TestAnAcceptedResultEndsTheRun(t *testing.T) {
	t.Parallel()
	h := newHarness(t, 0).open()
	bad := samplePlan()
	bad["units"] = []any{}
	id := h.startAs("planner", calls(t, "submit_plan", bad, "submit_plan", samplePlan(), "submit_plan", samplePlan()))
	events := h.until("completed")
	if got := text(events); !strings.Contains(got, "invalid_input") || strings.Count(got, "accepted as outcome-1") != 2 {
		t.Errorf("the agent saw %s", got)
	}
	if got := final(events).Run; got.Result == nil || got.Result.ID != "outcome-1" || got.Result.Tool != "submit_plan" || got.Resume {
		t.Errorf("run = %+v", got)
	}
	shown := false
	for _, e := range events {
		shown = shown || e.Type == "outcome" && strings.Contains(e.Text, `"approach": "Use n < high."`)
	}
	if !shown {
		t.Error("the page did not get the result")
	}
	h.post("/api/v1/runs/"+id+"/prompt", obj{"prompt": "again"}, 409)
	h.post("/api/v1/runs/"+id+"/resume", obj{"prompt": "again"}, 409)
	if got := callTool(t, (<-h.used).Tools[0], "get_card_context", obj{}); !strings.HasPrefix(got, "401") {
		t.Errorf("the token still works: %s", got)
	}
	if n := len(h.tools.Outcomes()); n != 1 {
		t.Errorf("%d outcomes", n)
	}
}

func TestTheDriverAnswersAnAgentsQuestion(t *testing.T) {
	t.Parallel()
	for action, want := range map[string]string{"accept": "exclusive", "decline": "declined"} {
		h := newHarness(t, 0).open()
		id := h.startAs("planner", calls(t, "ask_driver", obj{"topic": "Bounds", "question": "Is the upper bound exclusive?"}, "submit_plan", samplePlan()))
		events := h.until("waiting")
		if got := text(events); !strings.Contains(got, "waiting_for_driver") {
			t.Errorf("the agent went on: %s", got)
		}
		q := final(events).Run.Request
		if q == nil || !strings.HasPrefix(q.ID, "question-") || len(q.Fields) != 1 || q.Fields[0].Name != "answer" {
			t.Fatalf("request = %+v", q)
		}
		path := "/api/v1/runs/" + id + "/answer"
		for _, bad := range []obj{
			{"request_id": "question-9", "action": "accept", "content": obj{"answer": "x"}}, {"request_id": q.ID, "action": "accept"},
			{"request_id": q.ID, "action": "accept", "content": obj{"answer": " "}}, {"request_id": q.ID, "action": "maybe"},
			{"request_id": q.ID, "action": "accept", "content": obj{"answer": "x", "approve": "yes"}},
		} {
			if status, out := h.do(h.request(path, bad)); status != 422 && status != 409 {
				t.Errorf("%v = %d %v", bad, status, out)
			}
		}
		answer := obj{"request_id": q.ID, "action": action, "content": obj{"answer": "It is exclusive."}}
		if action == "decline" {
			delete(answer, "content")
		}
		h.post(path, answer, 200)
		if status, _ := h.do(h.request(path, answer)); status == 200 {
			t.Error("a second answer was accepted")
		}
		events = h.until("ready")
		b, err := os.ReadFile(filepath.Join(h.agent, "sessions", "fake-session-1.json")) // the same session went on
		if err != nil || !strings.Contains(string(b), want) || !strings.Contains(string(b), "Is the upper bound exclusive?") {
			t.Errorf("%s: the agent got %s, %v", action, b, err)
		}
		if final(events).AttemptID != id+".2" {
			t.Errorf("attempt = %s", final(events).AttemptID)
		}
	}
}

func TestAWaitingRunCanBeCancelled(t *testing.T) {
	t.Parallel()
	h := newHarness(t, 0).open()
	id := h.startAs("planner", calls(t, "ask_driver", obj{"topic": "a", "question": "b"}))
	h.until("waiting")
	h.post("/api/v1/runs/"+id+"/cancel", obj{}, 202)
	h.until("cancelled")
	h.post("/api/v1/runs/"+id+"/resume", obj{"prompt": calls(t, "submit_plan", samplePlan())}, 202)
	if got := text(h.until("completed")); !strings.Contains(got, "accepted") {
		t.Errorf("after the cancel: %s", got)
	}
}

func TestOneActiveRunForEachRole(t *testing.T) {
	t.Parallel()
	h := newHarness(t, 0).open()
	id := h.startAs("planner", "x")
	h.until("ready")
	h.post("/api/v1/runs", obj{"runner": "fake", "role": "planner", "unit": "unit-1", "prompt": "x"}, 409)
	h.post("/api/v1/runs/"+id+"/close", obj{}, 200)
	h.startAs("planner", "x")
	h.until("closed")
	h.until("ready")
	h.post("/api/v1/runs/"+id+"/resume", obj{"prompt": "x"}, 409)
}

func TestFailuresHaveAReason(t *testing.T) {
	t.Parallel()
	h := newHarness(t, 0).open()
	put := func(name, text string) {
		if err := os.WriteFile(filepath.Join(h.agent, name), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	h.post("/api/v1/signin", obj{"runner": "fake"}, 200)
	for scenario, want := range map[string]string{"rate-limit": "blocked limit", "overloaded": "blocked overloaded", "auth-lost": "blocked auth_required",
		"malformed": "failed protocol", "crash": "failed exited"} {
		h.start("fake:" + scenario)
		got := final(h.events(h.cursor, func(v view) bool { return v.Run != nil && (v.Run.State == "blocked" || v.Run.State == "failed") }))
		h.cursor = got.Seq
		if fmt.Sprintf("%s %s", got.Run.State, got.Run.Reason) != want || !got.Run.Resume {
			t.Errorf("%s = %+v, want %s", scenario, got.Run, want)
		}
	}
	// A limit is a reason to wait. Nothing may be sent again by itself.
	time.Sleep(200 * time.Millisecond)
	for i := range 5 {
		b, err := os.ReadFile(filepath.Join(h.agent, "sessions", fmt.Sprintf("fake-session-%d.json", i+1)))
		if err != nil || strings.Count(string(b), "fake:") != 1 {
			t.Errorf("session %d has %s, %v", i+1, b, err)
		}
	}
	put("quota.json", `{"pools":[{"poolId":"plan","meters":[{"meterId":"w","status":"exceeded","resetsAt":"2026-02-02T00:00:00Z"},{"meterId":"d","status":"ok","resetsAt":"2026-03-03T00:00:00Z"}]}]}`)
	h.start("fake:limit-without-reset")
	if got := final(h.until("blocked")).Run; got.ResetsAt != "2026-02-02T00:00:00Z" {
		t.Errorf("reset time from the usage report = %+v", got)
	}
}
