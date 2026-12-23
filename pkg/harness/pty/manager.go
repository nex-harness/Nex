package pty

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/nex-harness/nex/pkg/protocol"
)

const defaultRingBufferBytes = 128 * 1024

type platformPTY interface {
	io.ReadWriteCloser
	Resize(cols, rows uint16) error
	Wait() error
}

// SessionInfo describes an active remote PTY session on the Runner.
type SessionInfo struct {
	PTYID     string `json:"pty_id"`
	Title     string `json:"title"`
	Cwd       string `json:"cwd"`
	Shell     string `json:"shell"`
	Cols      uint16 `json:"cols"`
	Rows      uint16 `json:"rows"`
	CreatedAt int64  `json:"created_at"`
}

type ptySession struct {
	info   SessionInfo
	handle platformPTY
	ring   *RingBuffer
	closed chan struct{}
	// streamMu serializes ring writes + live output forwarding against re-attach snapshots so a
	// client never receives the same bytes from both the history replay and the live stream.
	streamMu sync.Mutex
	hold     bool
	written  int64
	closeMu  sync.Once
}

// Manager manages persistent interactive PTY sessions on a Runner.
type Manager struct {
	mu          sync.RWMutex
	sessions    map[string]*ptySession
	defaultWork string
}

// normalizeRequestedShell restricts client-requested shells to known names so a session can only
// ask for a supported interactive shell. An empty result means "use the Runner default".
func normalizeRequestedShell(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "bash":
		return "bash"
	case "zsh":
		return "zsh"
	case "sh":
		return "sh"
	default:
		return ""
	}
}

// NewManager creates a remote PTY Manager.
func NewManager(defaultWorkDir string) *Manager {
	return &Manager{
		sessions:    make(map[string]*ptySession),
		defaultWork: defaultWorkDir,
	}
}

type openPayload struct {
	PTYID        string `json:"pty_id,omitempty"` // If set and exists, re-attaches and replays ring buffer!
	WorkspaceCwd string `json:"workspace_cwd,omitempty"`
	Shell        string `json:"shell,omitempty"`
	Title        string `json:"title,omitempty"`
	Cols         uint16 `json:"cols"`
	Rows         uint16 `json:"rows"`
}

type openedPayload struct {
	SessionInfo
	History []byte `json:"history,omitempty"`
	// HistoryOnly tells the client that every byte produced before this reply is contained in
	// History, so any output frames it buffered while the request was in flight are duplicates.
	HistoryOnly bool `json:"history_only,omitempty"`
}

type resizePayload struct {
	PTYID string `json:"pty_id"`
	Cols  uint16 `json:"cols"`
	Rows  uint16 `json:"rows"`
}

type closePayload struct {
	PTYID string `json:"pty_id"`
}

// HandleControl processes pty.open, pty.resize, pty.close, and pty.list envelopes. The reply is
// written through respond (instead of being returned) so re-attach can flush history before live
// output resumes on the same connection.
func (m *Manager) HandleControl(
	_ context.Context,
	env protocol.Envelope,
	sendBinary func(frame []byte),
	sendClosed func(ptyID string),
	respond func(protocol.Envelope) error,
) error {
	switch env.Type {
	case protocol.TypePTYOpen:
		var req openPayload
		if err := json.Unmarshal(env.Payload, &req); err != nil {
			return err
		}
		if req.Cols == 0 {
			req.Cols = 100
		}
		if req.Rows == 0 {
			req.Rows = 30
		}

		// Re-attach to existing PTY session if requested and still alive!
		if req.PTYID != "" {
			m.mu.Lock()
			existing := m.sessions[req.PTYID]
			m.mu.Unlock()
			if existing != nil {
				existing.streamMu.Lock()
				if req.Cols >= 2 && req.Rows >= 2 {
					existing.info.Cols = req.Cols
					existing.info.Rows = req.Rows
					_ = existing.handle.Resize(req.Cols, req.Rows)
				}
				existing.hold = true
				infoCopy := existing.info
				hist := existing.ring.Snapshot()
				mark := existing.written
				existing.streamMu.Unlock()

				reply, envErr := protocol.NewEnvelope(protocol.TypePTYOpened, openedPayload{
					SessionInfo: infoCopy,
					History:     hist,
					HistoryOnly: true,
				})
				var sendErr error
				if envErr == nil {
					sendErr = respond(reply)
				}

				// Release the hold and forward anything produced while the reply was in flight.
				existing.streamMu.Lock()
				delta := existing.written - mark
				var tail []byte
				if delta > 0 {
					tail = existing.ring.Tail(int(delta))
				}
				existing.hold = false
				if len(tail) > 0 && sendBinary != nil {
					sendBinary(protocol.EncodePTYBinaryFrame(protocol.PTYBinaryStdout, req.PTYID, tail))
				}
				existing.streamMu.Unlock()

				if envErr != nil {
					return envErr
				}
				return sendErr
			}
		}

		cwd := req.WorkspaceCwd
		if cwd == "" {
			cwd = m.defaultWork
		}
		ptyID := uuid.NewString() // 36-char UUID fits fixed 36-byte binary header cleanly!
		h, shellUsed, err := startPlatformPTY(cwd, normalizeRequestedShell(req.Shell), req.Cols, req.Rows)
		if err != nil {
			return fmt.Errorf("pty open failed: %w", err)
		}

		title := req.Title
		if title == "" {
			title = "Nex"
		}
		sess := &ptySession{
			info: SessionInfo{
				PTYID:     ptyID,
				Title:     title,
				Cwd:       cwd,
				Shell:     shellUsed,
				Cols:      req.Cols,
				Rows:      req.Rows,
				CreatedAt: time.Now().UnixMilli(),
			},
			handle: h,
			ring:   NewRingBuffer(defaultRingBufferBytes),
			closed: make(chan struct{}),
		}

		m.mu.Lock()
		m.sessions[ptyID] = sess
		m.mu.Unlock()

		var closeNotifyOnce sync.Once
		notifyClosed := func() {
			closeNotifyOnce.Do(func() {
				if sendClosed != nil {
					sendClosed(ptyID)
				}
			})
		}

		// Watch shell process exit independently so `exit` / Ctrl+D closes the PTY promptly
		// even if a background child process inherited the slave PTY file descriptor.
		go func() {
			_ = h.Wait()
			time.Sleep(50 * time.Millisecond)
			m.removeAndClose(ptyID)
			notifyClosed()
		}()

		// Stream stdout/stderr bytes over binary fast-path and record into RingBuffer
		go func() {
			buf := make([]byte, 16*1024)
			for {
				n, rErr := h.Read(buf)
				if n > 0 {
					chunk := buf[:n]
					// Ring write and live forwarding are serialized with re-attach snapshots.
					sess.streamMu.Lock()
					_, _ = sess.ring.Write(chunk)
					sess.written += int64(n)
					if !sess.hold && sendBinary != nil {
						sendBinary(protocol.EncodePTYBinaryFrame(protocol.PTYBinaryStdout, ptyID, chunk))
					}
					sess.streamMu.Unlock()
				}
				if rErr != nil {
					break
				}
			}
			m.removeAndClose(ptyID)
			notifyClosed()
		}()

		reply, err := protocol.NewEnvelope(protocol.TypePTYOpened, openedPayload{
			SessionInfo: sess.info,
		})
		if err != nil {
			return err
		}
		return respond(reply)

	case protocol.TypePTYResize:
		var req resizePayload
		if err := json.Unmarshal(env.Payload, &req); err != nil {
			return err
		}
		m.mu.Lock()
		sess := m.sessions[req.PTYID]
		if sess != nil && req.Cols > 0 && req.Rows > 0 {
			sess.info.Cols = req.Cols
			sess.info.Rows = req.Rows
			_ = sess.handle.Resize(req.Cols, req.Rows)
		}
		m.mu.Unlock()
		reply, err := protocol.NewEnvelope(protocol.TypePTYResize, map[string]any{"ok": true})
		if err != nil {
			return err
		}
		return respond(reply)

	case protocol.TypePTYClose:
		var req closePayload
		if err := json.Unmarshal(env.Payload, &req); err != nil {
			return err
		}
		m.removeAndClose(req.PTYID)
		reply, err := protocol.NewEnvelope(protocol.TypePTYClosed, map[string]string{"pty_id": req.PTYID})
		if err != nil {
			return err
		}
		return respond(reply)

	case protocol.TypePTYList:
		m.mu.RLock()
		list := make([]SessionInfo, 0, len(m.sessions))
		for _, s := range m.sessions {
			list = append(list, s.info)
		}
		m.mu.RUnlock()
		reply, err := protocol.NewEnvelope(protocol.TypePTYListResp, map[string]any{"sessions": list})
		if err != nil {
			return err
		}
		return respond(reply)

	default:
		return fmt.Errorf("unsupported PTY control type %q", env.Type)
	}
}

// WriteStdin writes raw terminal keystrokes into an active PTY session.
func (m *Manager) WriteStdin(ptyID string, data []byte) error {
	m.mu.RLock()
	sess := m.sessions[ptyID]
	m.mu.RUnlock()
	if sess == nil {
		return errors.New("pty session not found: " + ptyID)
	}
	_, err := sess.handle.Write(data)
	return err
}

func (m *Manager) removeAndClose(ptyID string) {
	m.mu.Lock()
	sess := m.sessions[ptyID]
	delete(m.sessions, ptyID)
	m.mu.Unlock()
	if sess != nil {
		sess.closeMu.Do(func() {
			close(sess.closed)
			_ = sess.handle.Close()
		})
	}
}

// CloseAll terminates all active PTY sessions on Runner shutdown.
func (m *Manager) CloseAll() {
	m.mu.RLock()
	ids := make([]string, 0, len(m.sessions))
	for id := range m.sessions {
		ids = append(ids, id)
	}
	m.mu.RUnlock()
	for _, id := range ids {
		m.removeAndClose(id)
	}
}

// HasActiveInWorkDir reports whether any open PTY has its Cwd equal to or nested inside dir.
func (m *Manager) HasActiveInWorkDir(dir string) bool {
	target := filepath.Clean(strings.TrimSpace(dir))
	if target == "" {
		return false
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	for _, sess := range m.sessions {
		if sess == nil {
			continue
		}
		cwd := filepath.Clean(strings.TrimSpace(sess.info.Cwd))
		if cwd == target || strings.HasPrefix(cwd, target+string(filepath.Separator)) {
			return true
		}
	}
	return false
}

// CloseByWorkDir terminates any active PTYs rooted inside dir (used before deleting a worktree).
func (m *Manager) CloseByWorkDir(dir string) {
	target := filepath.Clean(strings.TrimSpace(dir))
	if target == "" {
		return
	}
	m.mu.RLock()
	var ids []string
	for id, sess := range m.sessions {
		if sess == nil {
			continue
		}
		cwd := filepath.Clean(strings.TrimSpace(sess.info.Cwd))
		if cwd == target || strings.HasPrefix(cwd, target+string(filepath.Separator)) {
			ids = append(ids, id)
		}
	}
	m.mu.RUnlock()
	for _, id := range ids {
		m.removeAndClose(id)
	}
}
