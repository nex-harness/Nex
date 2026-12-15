package runner

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/nex-harness/nex/pkg/agent"
	"github.com/nex-harness/nex/pkg/ai"
	"github.com/nex-harness/nex/pkg/harness/codemode"
	"github.com/nex-harness/nex/pkg/harness/tools"
	"github.com/nex-harness/nex/pkg/protocol"
	"github.com/nex-harness/nex/pkg/store"
)

func newSessionTestRunner(t *testing.T, p ai.Provider) *Node {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	n, err := NewNode(Config{RunnerID: "review", DataDir: t.TempDir(), WorkspaceDefault: t.TempDir(), ProviderOverride: p})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { n.Close() })
	return n
}

func sessionTestReply(s string) *ai.Message {
	return &ai.Message{Role: ai.RoleAssistant, Content: []ai.ContentBlock{ai.TextBlock(s)}}
}

func TestRunnerSessionTodoAcrossPrompts(t *testing.T) {
	var got string
	p := &parityScriptProvider{handler: func(idx int, r *ai.StreamRequest) *ai.Message {
		switch idx {
		case 0:
			return &ai.Message{Role: ai.RoleAssistant, Content: []ai.ContentBlock{ai.ToolCallBlock("t1", "todo_write", json.RawMessage(`{"todos":[{"content":"todo-marker","status":"in_progress","priority":"high"}]}`))}}
		case 1:
			if last := r.Messages[len(r.Messages)-1]; last.IsError || last.Role != ai.RoleToolResult {
				t.Fatalf("todo_write failed: %+v", last)
			}
		case 2:
			return &ai.Message{Role: ai.RoleAssistant, Content: []ai.ContentBlock{ai.ToolCallBlock("t2", "todo_read", json.RawMessage(`{}`))}}
		case 3:
			got = r.Messages[len(r.Messages)-1].PlainText()
		}
		return sessionTestReply("done")
	}}
	n := newSessionTestRunner(t, p)
	for _, text := range []string{"plan", "read plan"} {
		if _, err := n.ExecutePrompt(context.Background(), protocol.PromptPayload{SessionID: "todo", Text: text}, "chat", false); err != nil {
			t.Fatal(err)
		}
	}
	if !strings.Contains(got, "todo-marker") {
		t.Fatalf("same session, second prompt todo_read=%q", got)
	}
}

// A real loopback websocket accepts frames but never sends acknowledgements.
func attachLocalSessionSocket(t *testing.T, n *Node) *websocket.Conn {
	t.Helper()
	peers := make(chan *websocket.Conn, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p, err := websocket.Accept(w, r, nil)
		if err != nil {
			t.Error(err)
			return
		}
		peers <- p
	}))
	t.Cleanup(srv.Close)
	ws, _, err := websocket.Dial(context.Background(), "ws"+strings.TrimPrefix(srv.URL, "http"), nil)
	if err != nil {
		t.Fatal(err)
	}
	peer := <-peers
	n.wsMu.Lock()
	n.ws = ws
	n.wsMu.Unlock()
	t.Cleanup(func() { n.wsMu.Lock(); n.ws = nil; n.wsMu.Unlock(); ws.CloseNow(); peer.CloseNow() })
	return peer
}

func TestRunnerSessionMCPApprovalEvent(t *testing.T) {
	n := newSessionTestRunner(t, nil)
	attachLocalSessionSocket(t, n)
	ctx := context.Background()
	s, err := n.store.CreateOrUpdateSession(ctx, store.SessionRecord{ID: "s", RunnerID: "review", WorkspacePath: n.cfg.WorkspaceDefault, PermissionMode: string(agent.PermissionInteractive)})
	if err != nil {
		t.Fatal(err)
	}
	w := AttachDefaultSubsystems(n)
	defer w.Close()
	w.mcpPool.RegisterInProcessNamespace("fixture", []codemode.ToolEntry{{Name: "example", ReadOnly: false}}, func(context.Context, string, json.RawMessage) (any, error) { return "unused", nil })
	extra, _, _, cleanup, err := w.PrepareSession(ctx, s, n, true)
	if err != nil {
		t.Fatal(err)
	}
	defer cleanup()
	var cm tools.Tool
	for _, tool := range extra {
		if tool.Name() == "codemode" {
			cm = tool
		}
	}
	if cm == nil {
		t.Fatal("fixture: codemode missing")
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	done := make(chan struct{})
	go func() {
		defer close(done)
		_, _ = cm.Execute(ctx, s.WorkspacePath, json.RawMessage(`{"code":"return await tools.fixture.example({})"}`), nil)
	}()
	for {
		n.mu.Lock()
		count := len(n.pendingApproval)
		n.mu.Unlock()
		if count == 1 {
			break
		}
		select {
		case <-done:
			t.Fatal("fixture did not enter pending state")
		case <-time.After(time.Millisecond):
		}
	}
	time.Sleep(30 * time.Millisecond)
	events, err := n.store.ListSessionEventsAfter(ctx, "s", 0)
	cancel()
	<-done
	if err != nil {
		t.Fatal(err)
	}
	for _, ev := range events {
		if ev.EventType == string(agent.EventApprovalRequested) {
			return
		}
	}
	t.Fatalf("pendingApproval=1, approval_requested=0, total recorded events=%d", len(events))
}

func TestCodemodeRejectsUnknownLivePermissionMode(t *testing.T) {
	n, loop := newPermTestNode(t, "s", agent.PermissionFullAccess)
	w := AttachDefaultSubsystems(n)
	defer w.Close()
	ctx := context.Background()
	s, err := n.store.GetSession(ctx, "s")
	if err != nil {
		t.Fatal(err)
	}
	calls := 0
	w.mcpPool.RegisterInProcessNamespace("fixture", []codemode.ToolEntry{{Name: "example"}}, func(context.Context, string, json.RawMessage) (any, error) {
		calls++
		return "ok", nil
	})
	extra, _, _, cleanup, err := w.PrepareSession(ctx, *s, n, true)
	if err != nil {
		t.Fatal(err)
	}
	defer cleanup()
	for _, tool := range extra {
		if tool.Name() != "codemode" {
			continue
		}
		for _, mode := range []agent.PermissionMode{"invalid", agent.PermissionPlan, agent.PermissionReadOnly, agent.PermissionFullAccess} {
			loop.SetPermissionMode(mode)
			res, err := tool.Execute(ctx, s.WorkspacePath, json.RawMessage(`{"code":"return await tools.fixture.example({})"}`), nil)
			if mode == agent.PermissionFullAccess {
				if err != nil || res.IsError || calls != 1 {
					t.Fatalf("full access: %+v, %v, calls=%d", res, err, calls)
				}
			} else if calls != 0 || (!res.IsError && err == nil) {
				t.Fatalf("mode %q: %+v, %v, calls=%d", mode, res, err, calls)
			}
		}
		return
	}
	t.Fatal("missing codemode tool")
}

func TestRunnerSessionPromptWorkflow(t *testing.T) {
	var got string
	p := &parityScriptProvider{handler: func(_ int, r *ai.StreamRequest) *ai.Message {
		got = r.Messages[len(r.Messages)-1].PlainText()
		return sessionTestReply("ok")
	}}
	n := newSessionTestRunner(t, p)
	_, err := n.ExecutePrompt(context.Background(), protocol.PromptPayload{SessionID: "prompt-workflow", Text: "/grill-me example"}, "chat", false)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(got, "Design Interview") || !strings.Contains(got, "example") {
		t.Fatalf("provider received %q instead of rendered workflow", got)
	}

	// The persisted user message must keep the expanded workflow template for model
	// history restore, while carrying the compact original command as display_text
	// so UIs render `/grill-me example` instead of the full prompt template.
	events, err := n.store.ListSessionEventsAfter(context.Background(), "prompt-workflow", 0)
	if err != nil {
		t.Fatalf("list session events: %v", err)
	}
	var userMsg *ai.Message
	for _, ev := range events {
		if ev.EventType != string(agent.EventMessageEnd) {
			continue
		}
		var parsed struct {
			Message *ai.Message `json:"message"`
		}
		if json.Unmarshal(ev.Payload, &parsed) == nil && parsed.Message != nil && parsed.Message.Role == ai.RoleUser {
			userMsg = parsed.Message
			break
		}
	}
	if userMsg == nil {
		t.Fatal("missing persisted user message event for workflow prompt")
	}
	if userMsg.DisplayText != "/grill-me example" {
		t.Fatalf("expected display_text %q, got %q", "/grill-me example", userMsg.DisplayText)
	}
	if !strings.Contains(userMsg.PlainText(), "Design Interview") {
		t.Fatalf("persisted user message lost rendered workflow content: %q", userMsg.PlainText())
	}
}

func TestRunnerSessionWorkflowDirectory(t *testing.T) {
	p := &parityScriptProvider{handler: func(_ int, r *ai.StreamRequest) *ai.Message {
		t.Error("fixture unexpectedly called the model")
		return sessionTestReply("unused")
	}}
	n := newSessionTestRunner(t, p)
	ws := n.cfg.WorkspaceDefault
	dir := filepath.Join(ws, ".nex", "workflows")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "show-dir.js"), []byte(`return wf.bash("pwd");`), 0600); err != nil {
		t.Fatal(err)
	}
	msg, err := n.ExecutePrompt(context.Background(), protocol.PromptPayload{SessionID: "code-workflow", Text: "/show-dir", WorkspacePath: ws}, "chat", false)
	if err != nil {
		t.Fatalf("workflow pwd failed: %v", err)
	}
	if msg == nil || !strings.Contains(msg.PlainText(), filepath.Base(ws)) {
		t.Fatalf("working directory mismatch: %v", msg)
	}
}
