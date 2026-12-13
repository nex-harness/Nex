package subagent

import (
	"fmt"
	"sync"

	"github.com/nex-harness/nex/pkg/ai"
)

// Each subagent tool belongs to one parent run. A detached child may outlive
// that run after an abort, but can never start or inject into a different run.
type reports struct {
	mu       sync.Mutex
	pending  int
	ready    chan struct{}
	messages []ai.Message
}

func (r *reports) start() {
	if r == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.pending == 0 {
		r.ready = make(chan struct{})
	}
	r.pending++
}

func (r *reports) finish(id, summary string) {
	if r == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if id != "" {
		r.messages = append(r.messages, ai.NewUserTextMessage(fmt.Sprintf("[Background subagent %s completed]\n%s", id, summary)))
	}
	r.pending--
	if r.pending == 0 {
		close(r.ready)
		r.ready = nil
	}
}

// TakeReports atomically drains completed results and returns a barrier for
// outstanding children. A nil barrier means the next reply can be final.
func (t *subagentTool) TakeReports() ([]ai.Message, <-chan struct{}) {
	r := &t.reports
	r.mu.Lock()
	defer r.mu.Unlock()
	msgs := r.messages
	r.messages = nil
	return msgs, r.ready
}

// Called under Manager.mu, including cancellation and remote spawn failures.
func (e *runningEntry) finishReport(id, summary string) {
	e.reports.finish(id, summary)
	e.reports = nil
}
