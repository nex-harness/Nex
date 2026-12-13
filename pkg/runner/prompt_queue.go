package runner

import (
	"context"
	"errors"
)

// Register before loading history and hold the slot until the final idle write.
// Independent sessions can still run concurrently. Cancellation removes a
// waiting request without handing the slot to two successors.
type promptSlot struct {
	ready  chan struct{}
	cancel context.CancelFunc
}

func (n *Node) acquirePrompt(ctx context.Context, id string) (context.Context, func(), error) {
	n.mu.Lock()
	if n.draining {
		n.mu.Unlock()
		return nil, nil, errors.New("runner is draining for update")
	}
	if n.promptQueues == nil {
		n.promptQueues = make(map[string][]*promptSlot)
	}
	ctx, cancel := context.WithCancel(ctx)
	slot := &promptSlot{ready: make(chan struct{}), cancel: cancel}
	queue := append(n.promptQueues[id], slot)
	n.promptQueues[id] = queue
	n.activeTurns++
	if len(queue) == 1 {
		close(slot.ready)
	}
	n.mu.Unlock()

	release := func() {
		cancel()
		n.mu.Lock()
		defer n.mu.Unlock()
		queue := n.promptQueues[id]
		for i, s := range queue {
			if s != slot {
				continue
			}
			copy(queue[i:], queue[i+1:])
			queue[len(queue)-1] = nil
			queue = queue[:len(queue)-1]
			n.activeTurns--
			if len(queue) == 0 {
				delete(n.promptQueues, id)
			} else {
				n.promptQueues[id] = queue
				if i == 0 {
					close(queue[0].ready)
				}
			}
			break
		}
	}
	select {
	case <-slot.ready:
	case <-ctx.Done():
	}
	if err := ctx.Err(); err != nil {
		release()
		return nil, nil, err
	}
	return ctx, release, nil
}
