package pty

import (
	"bytes"
	"context"
	"encoding/json"
	"os/exec"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nex-harness/nex/pkg/protocol"
)

// respondInto captures the reply envelope a HandleControl call would have sent.
func respondInto(reply *protocol.Envelope) func(protocol.Envelope) error {
	return func(env protocol.Envelope) error {
		*reply = env
		return nil
	}
}

func TestRingBufferWrapAround(t *testing.T) {
	rb := NewRingBuffer(8)
	_, _ = rb.Write([]byte("12345"))
	if string(rb.Snapshot()) != "12345" {
		t.Fatalf("expected 12345, got %q", string(rb.Snapshot()))
	}
	_, _ = rb.Write([]byte("67890"))
	if string(rb.Snapshot()) != "34567890" {
		t.Fatalf("expected 34567890 after wrap, got %q", string(rb.Snapshot()))
	}
}

func TestPTYManagerOpenIOAndReconnectReplay(t *testing.T) {
	ctx := context.Background()
	mgr := NewManager(t.TempDir())
	defer mgr.CloseAll()

	var mu sync.Mutex
	var outBuf bytes.Buffer

	openEnv, _ := protocol.NewEnvelope(protocol.TypePTYOpen, map[string]any{
		"shell": "/bin/sh",
		"cols":  80,
		"rows":  24,
	})
	var resp protocol.Envelope
	err := mgr.HandleControl(ctx, openEnv, func(frame []byte) {
		op, _, chunk, decErr := protocol.DecodePTYBinaryFrame(frame)
		if decErr == nil && op == protocol.PTYBinaryStdout {
			mu.Lock()
			outBuf.Write(chunk)
			mu.Unlock()
		}
	}, nil, respondInto(&resp))
	if err != nil {
		t.Fatalf("PTY open failed: %v", err)
	}

	var opened struct {
		PTYID string `json:"pty_id"`
	}
	_ = json.Unmarshal(resp.Payload, &opened)
	if opened.PTYID == "" {
		t.Fatalf("empty pty_id")
	}

	if err := mgr.WriteStdin(opened.PTYID, []byte("echo GHOSTTY_PTY_OK\n")); err != nil {
		t.Fatalf("WriteStdin: %v", err)
	}

	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		mu.Lock()
		got := outBuf.String()
		mu.Unlock()
		if strings.Contains(got, "GHOSTTY_PTY_OK") {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}

	mu.Lock()
	gotOut := outBuf.String()
	mu.Unlock()
	if !strings.Contains(gotOut, "GHOSTTY_PTY_OK") {
		t.Fatalf("expected GHOSTTY_PTY_OK in PTY binary output, got %q", gotOut)
	}

	// Resize & Re-attach (verifying RingBuffer history replay!)
	resizeEnv, _ := protocol.NewEnvelope(protocol.TypePTYResize, map[string]any{
		"pty_id": opened.PTYID, "cols": 120, "rows": 40,
	})
	var resizeResp protocol.Envelope
	if err := mgr.HandleControl(ctx, resizeEnv, nil, nil, respondInto(&resizeResp)); err != nil {
		t.Fatalf("PTY resize failed: %v", err)
	}

	reattachEnv, _ := protocol.NewEnvelope(protocol.TypePTYOpen, map[string]any{
		"pty_id": opened.PTYID, "cols": 120, "rows": 40,
	})
	var reResp protocol.Envelope
	if err := mgr.HandleControl(ctx, reattachEnv, nil, nil, respondInto(&reResp)); err != nil {
		t.Fatalf("PTY reattach failed: %v", err)
	}
	var reOpened struct {
		History     []byte `json:"history"`
		HistoryOnly bool   `json:"history_only"`
	}
	_ = json.Unmarshal(reResp.Payload, &reOpened)
	if !strings.Contains(string(reOpened.History), "GHOSTTY_PTY_OK") {
		t.Fatalf("expected RingBuffer replay on reattach, got %q", string(reOpened.History))
	}
	// Re-attach must advertise that history covers every byte so the client can drop duplicate
	// in-flight output frames instead of replaying them twice.
	if !reOpened.HistoryOnly {
		t.Fatalf("expected history_only=true on reattach, got %s", string(reResp.Payload))
	}

	closeEnv, _ := protocol.NewEnvelope(protocol.TypePTYClose, map[string]any{"pty_id": opened.PTYID})
	var closeResp protocol.Envelope
	_ = mgr.HandleControl(ctx, closeEnv, nil, nil, respondInto(&closeResp))
}

func TestPTYManagerShellExitFiresSendClosed(t *testing.T) {
	ctx := context.Background()
	mgr := NewManager(t.TempDir())
	defer mgr.CloseAll()

	closedCh := make(chan string, 2)
	openEnv, _ := protocol.NewEnvelope(protocol.TypePTYOpen, map[string]any{
		"shell": "/bin/sh",
		"cols":  80,
		"rows":  24,
	})
	var resp protocol.Envelope
	err := mgr.HandleControl(ctx, openEnv, nil, func(closedID string) {
		closedCh <- closedID
	}, respondInto(&resp))
	if err != nil {
		t.Fatalf("PTY open failed: %v", err)
	}
	var opened SessionInfo
	if err := json.Unmarshal(resp.Payload, &opened); err != nil || opened.PTYID == "" {
		t.Fatalf("invalid opened payload: %s err=%v", string(resp.Payload), err)
	}

	if err := mgr.WriteStdin(opened.PTYID, []byte("exit\n")); err != nil {
		t.Fatalf("WriteStdin exit failed: %v", err)
	}

	select {
	case gotID := <-closedCh:
		if gotID != opened.PTYID {
			t.Fatalf("expected closed pty_id=%q, got %q", opened.PTYID, gotID)
		}
	case <-time.After(3 * time.Second):
		t.Fatalf("timed out waiting for sendClosed after shell exit")
	}

	// Ensure sendClosed fired at most once and session was removed from Manager.
	select {
	case extra := <-closedCh:
		t.Fatalf("expected sendClosed to fire once, got extra %q", extra)
	case <-time.After(100 * time.Millisecond):
	}
	if err := mgr.WriteStdin(opened.PTYID, []byte("echo still_alive\n")); err == nil {
		t.Fatalf("expected WriteStdin to fail after PTY exited and was removed")
	}
}

func TestRingBufferTail(t *testing.T) {
	rb := NewRingBuffer(8)
	_, _ = rb.Write([]byte("abc"))
	if got := string(rb.Tail(2)); got != "bc" {
		t.Fatalf("expected bc, got %q", got)
	}
	if got := string(rb.Tail(99)); got != "abc" {
		t.Fatalf("expected abc (clamped to buffered length), got %q", got)
	}
	_, _ = rb.Write([]byte("defghij"))
	// Buffer wrapped: chronological content is "cdefghij".
	if got := string(rb.Tail(3)); got != "hij" {
		t.Fatalf("expected hij, got %q", got)
	}
	if got := string(rb.Tail(8)); got != "cdefghij" {
		t.Fatalf("expected full wrapped buffer cdefghij, got %q", got)
	}
}

func TestNormalizeRequestedShell(t *testing.T) {
	cases := map[string]string{
		"":           "",
		"bash":       "bash",
		" ZSH ":      "zsh",
		"sh":         "sh",
		"/bin/zsh":   "",
		"rm -rf /":   "",
		"powershell": "",
	}
	for in, want := range cases {
		if got := normalizeRequestedShell(in); got != want {
			t.Fatalf("normalizeRequestedShell(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestPTYManagerShellSelection(t *testing.T) {
	if _, err := exec.LookPath("bash"); err != nil {
		t.Skip("bash not installed on this host")
	}
	ctx := context.Background()
	mgr := NewManager(t.TempDir())
	defer mgr.CloseAll()

	openEnv, _ := protocol.NewEnvelope(protocol.TypePTYOpen, map[string]any{
		"shell": "bash",
		"cols":  80,
		"rows":  24,
	})
	var resp protocol.Envelope
	if err := mgr.HandleControl(ctx, openEnv, nil, nil, respondInto(&resp)); err != nil {
		t.Fatalf("PTY open with bash failed: %v", err)
	}
	var opened SessionInfo
	if err := json.Unmarshal(resp.Payload, &opened); err != nil {
		t.Fatalf("decode opened: %v", err)
	}
	if !strings.HasSuffix(opened.Shell, "bash") {
		t.Fatalf("expected bash shell, got %q", opened.Shell)
	}
}
