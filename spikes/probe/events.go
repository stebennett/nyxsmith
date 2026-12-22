package probe

import (
	"sync"
	"time"

	"github.com/stebennett/nyxsmith/spikes/adapters"
	"github.com/stebennett/nyxsmith/spikes/gateway"
)

// event is one entry in the public log. Sequence numbers start at 1 and have no
// gaps, so a browser can continue from the last one it saw.
type event struct {
	Seq    int64         `json:"seq"`
	Time   time.Time     `json:"time"`
	Type   string        `json:"type"` // run, message, tool, question, approval, resolved, denied, other, audit, gate, command, resync
	RunID  string        `json:"run_id,omitempty"`
	Runner string        `json:"runner,omitempty"`
	Kind   adapters.Kind `json:"kind,omitempty"`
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
	e.Seq, e.Time = l.last, time.Now().UTC()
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
		resync := event{Seq: first, Time: time.Now().UTC(), Type: "resync"}
		return append([]event{resync}, l.events...), l.added
	}
	return append([]event(nil), l.events[cursor-first:]...), l.added
}
