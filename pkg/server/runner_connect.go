package server

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/nex-harness/nex/pkg/ai"
	"github.com/nex-harness/nex/pkg/protocol"
	"github.com/nex-harness/nex/pkg/store"
)

const defaultRunnerConnectTimeout = 5 * time.Second

// pendingPromptDispatch tracks a session.prompt waiting for its offline runner to reconnect.
type pendingPromptDispatch struct {
	sessionID string
	runnerID  string
	text      string
	images    []ai.ContentBlock
	cancel    chan struct{}
	done      chan struct{}
}

func (pp *pendingPromptDispatch) isCanceled() bool {
	if pp == nil {
		return true
	}
	select {
	case <-pp.cancel:
		return true
	default:
		return false
	}
}

func (s *Server) effectiveRunnerConnectTimeout() time.Duration {
	if s.runnerConnectTimeout > 0 {
		return s.runnerConnectTimeout
	}
	return defaultRunnerConnectTimeout
}

// notifyRunnerOnlineLocked wakes all goroutines waiting for runnerID to register online.
// Caller must hold s.mu.
func (s *Server) notifyRunnerOnlineLocked(runnerID string) {
	waiters := s.runnerOnlineWaiters[runnerID]
	if len(waiters) == 0 {
		return
	}
	delete(s.runnerOnlineWaiters, runnerID)
	for _, ch := range waiters {
		close(ch)
	}
}

func (s *Server) waitForRunnerOnline(ctx context.Context, runnerID string) error {
	s.mu.Lock()
	if s.runners[runnerID] != nil {
		s.mu.Unlock()
		return nil
	}
	ch := make(chan struct{})
	s.runnerOnlineWaiters[runnerID] = append(s.runnerOnlineWaiters[runnerID], ch)
	s.mu.Unlock()

	select {
	case <-ch:
		return nil
	case <-ctx.Done():
		s.removeRunnerOnlineWaiter(runnerID, ch)
		// Re-check after removal to close the tiny race with notifyRunnerOnlineLocked.
		s.mu.RLock()
		online := s.runners[runnerID] != nil
		s.mu.RUnlock()
		if online {
			return nil
		}
		return ctx.Err()
	}
}

func (s *Server) removeRunnerOnlineWaiter(runnerID string, ch chan struct{}) {
	s.mu.Lock()
	defer s.mu.Unlock()
	list := s.runnerOnlineWaiters[runnerID]
	for i, c := range list {
		if c == ch {
			list = append(list[:i], list[i+1:]...)
			break
		}
	}
	if len(list) == 0 {
		delete(s.runnerOnlineWaiters, runnerID)
	} else {
		s.runnerOnlineWaiters[runnerID] = list
	}
}

// ensureRunnerOnline wakes a Server -> Runner active-dial target (when configured) and waits
// until the runner completes its WebSocket hello registration. Returns nil immediately when
// the runner is already online, or a descriptive error on timeout / non-reverse-dial runner.
func (s *Server) ensureRunnerOnline(ctx context.Context, runnerID string) error {
	runnerID = strings.TrimSpace(runnerID)
	if runnerID == "" {
		return fmt.Errorf("runner id is required")
	}
	s.mu.RLock()
	online := s.runners[runnerID] != nil
	s.mu.RUnlock()
	if online {
		return nil
	}
	if s.reverseDial == nil || s.store == nil {
		return fmt.Errorf("target runner is offline: %s", runnerID)
	}
	target, err := s.store.GetReverseDialTargetByRunner(ctx, runnerID)
	if err != nil || target == nil || !target.Enabled || strings.TrimSpace(target.DialAddr) == "" {
		return fmt.Errorf("target runner is offline: %s", runnerID)
	}
	s.reverseDial.WakeTarget(*target)

	timeout := s.effectiveRunnerConnectTimeout()
	waitCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	if err := s.waitForRunnerOnline(waitCtx, runnerID); err != nil {
		lastErr := ""
		if st, ok := s.reverseDial.runtimeState(target.ID); ok {
			lastErr = strings.TrimSpace(st.LastError)
		}
		if lastErr != "" {
			return fmt.Errorf("runner %s did not come online within %s: %s", runnerID, timeout, lastErr)
		}
		return fmt.Errorf("runner %s did not come online within %s", runnerID, timeout)
	}
	s.mu.RLock()
	online = s.runners[runnerID] != nil
	s.mu.RUnlock()
	if !online {
		return fmt.Errorf("target runner is offline: %s", runnerID)
	}
	return nil
}

func (s *Server) registerPendingPrompt(sessionID, runnerID, text string, images []ai.ContentBlock) *pendingPromptDispatch {
	pp := &pendingPromptDispatch{
		sessionID: sessionID,
		runnerID:  runnerID,
		text:      text,
		images:    images,
		cancel:    make(chan struct{}),
		done:      make(chan struct{}),
	}
	s.mu.Lock()
	if old := s.pendingPrompts[sessionID]; old != nil {
		select {
		case <-old.cancel:
		default:
			close(old.cancel)
		}
	}
	s.pendingPrompts[sessionID] = pp
	s.mu.Unlock()
	return pp
}

// takePendingPromptForDispatch atomically verifies the pending prompt was not canceled by an
// abort and removes it from the registry before forwarding to the runner.
func (s *Server) takePendingPromptForDispatch(sessionID string, pp *pendingPromptDispatch) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.pendingPrompts[sessionID] != pp {
		return false
	}
	select {
	case <-pp.cancel:
		return false
	default:
	}
	delete(s.pendingPrompts, sessionID)
	return true
}

func (s *Server) finishPendingPrompt(sessionID string, pp *pendingPromptDispatch) {
	s.mu.Lock()
	if s.pendingPrompts[sessionID] == pp {
		delete(s.pendingPrompts, sessionID)
	}
	s.mu.Unlock()
	close(pp.done)
}

func (s *Server) cancelPendingPrompt(sessionID string) *pendingPromptDispatch {
	s.mu.Lock()
	pp := s.pendingPrompts[sessionID]
	if pp != nil {
		delete(s.pendingPrompts, sessionID)
		select {
		case <-pp.cancel:
		default:
			close(pp.cancel)
		}
	}
	s.mu.Unlock()
	return pp
}

func (s *Server) pendingPromptDone(sessionID string) <-chan struct{} {
	if strings.TrimSpace(sessionID) == "" {
		return nil
	}
	s.mu.RLock()
	pp := s.pendingPrompts[sessionID]
	s.mu.RUnlock()
	if pp == nil {
		return nil
	}
	return pp.done
}

func (s *Server) persistUserMessageEvent(ctx context.Context, sessionID, runnerID, text string, images []ai.ContentBlock) {
	var blocks []ai.ContentBlock
	if strings.TrimSpace(text) != "" {
		blocks = append(blocks, ai.TextBlock(text))
	}
	blocks = append(blocks, images...)
	if len(blocks) == 0 {
		return
	}
	raw, err := json.Marshal(map[string]any{
		"type": "message_end",
		"message": ai.Message{
			Role:      ai.RoleUser,
			Content:   blocks,
			Timestamp: time.Now().UnixMilli(),
		},
	})
	if err != nil {
		return
	}
	savedEv, err := s.store.AppendSessionEvent(ctx, store.SessionEvent{
		SessionID: sessionID,
		TurnIdx:   0,
		EventType: "message_end",
		Payload:   raw,
	}, false)
	if err != nil {
		return
	}
	outEnv, _ := protocol.NewEnvelope(protocol.TypeSessionEvent, savedEv)
	outEnv.SessionID = savedEv.SessionID
	outEnv.RunnerID = runnerID
	outEnv.Seq = savedEv.Seq
	s.broadcastSessionEvent(ctx, savedEv.SessionID, outEnv)
}

func (s *Server) finalizeCanceledPendingPrompt(ctx context.Context, sessionID string, pp *pendingPromptDispatch) {
	if pp == nil {
		return
	}
	runnerID := pp.runnerID
	if runnerID == "" {
		if sess, err := s.store.GetSession(ctx, sessionID); err == nil && sess != nil {
			runnerID = sess.RunnerID
		}
	}
	s.persistUserMessageEvent(ctx, sessionID, runnerID, pp.text, pp.images)
	s.markHistorySyncNeeded(sessionID)
	s.finalizeSessionInterrupted(ctx, sessionID, runnerID, "aborted")
}
