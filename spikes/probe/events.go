package probe

import (
	"sync"
	"time"

	"github.com/stebennett/nyxsmith/spikes/adapters"
	"github.com/stebennett/nyxsmith/spikes/gateway"
)

// eventSchema is the version of the envelope.
const eventSchema = 1

// event is the normalised envelope of technical specification section 8.1.
// Sequence numbers start at 1 and have no gaps, so a browser can continue from
// the last one it saw.
type event struct {
	SchemaVersion int       `json:"schema_version"`
	RunID         string    `json:"run_id,omitempty"`
	AttemptID     string    `json:"attempt_id,omitempty"` // one agent process of the run
	Sequence      int64     `json:"sequence"`
	Kind          string    `json:"kind"` // run, message, tool, question, approval, resolved, denied, outcome, recovered, audit, gate, command, resync and others
	Timestamp     time.Time `json:"timestamp"`
	Payload       payload   `json:"payload"`
}

type payload struct {
	Runner string        `json:"runner,omitempty"`
	Source adapters.Kind `json:"source,omitempty"` // fake or real
	Role   gateway.Role  `json:"role,omitempty"`
	Unit   string        `json:"unit,omitempty"`
	Text   string        `json:"text,omitempty"`
	Run    *runView      `json:"run,omitempty"`
}

// eventLog keeps the most recent events in memory.
type eventLog struct {
	mu     sync.Mutex
	max    int
	last   int64
	events []event
	added  chan struct{} // closed and replaced for each new event
}

func newEventLog(maxEvents int) *eventLog {
	return &eventLog{max: maxEvents, added: make(chan struct{})}
}

func (l *eventLog) add(e event) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.last++
	e.SchemaVersion, e.Sequence, e.Timestamp = eventSchema, l.last, time.Now().UTC()
	l.events = append(l.events, e)
	if len(l.events) > l.max {
		l.events = append([]event(nil), l.events[len(l.events)-l.max:]...)
	}
	close(l.added)
	l.added = make(chan struct{})
}

// after returns the events that follow cursor, and a channel that closes when
// there are more. If some are no longer kept, or the cursor is from another
// process, the first event is a resync and all kept events follow.
func (l *eventLog) after(cursor int64) ([]event, <-chan struct{}) {
	l.mu.Lock()
	defer l.mu.Unlock()
	first := l.last - int64(len(l.events)) // the cursor just before the oldest event
	if cursor < first || cursor > l.last {
		resync := event{SchemaVersion: eventSchema, Sequence: first, Timestamp: time.Now().UTC(), Kind: "resync"}
		return append([]event{resync}, l.events...), l.added
	}
	return append([]event(nil), l.events[cursor-first:]...), l.added
}
