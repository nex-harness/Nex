package runner

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nex-harness/nex/pkg/acp"
	"github.com/nex-harness/nex/pkg/agent"
	"github.com/nex-harness/nex/pkg/harness/subagent"
	"github.com/nex-harness/nex/pkg/protocol"
	"github.com/nex-harness/nex/pkg/store"
)

const (
	acpFakeSessionID = "fake-sess-1"
	acpFakeReply     = "hello from fake grok"
)

// acpFakeScript is a stand-in for the `grok` ACP CLI. It speaks JSON-RPC over
// stdio and accepts both newline-delimited JSON and Content-Length framing,
// replying in whichever framing the client used first. It never touches the
// network and never runs a real agent.
const acpFakeScript = `#!/usr/bin/env python3
import json
import os
import sys
import threading

# The real launcher rebuilds the child environment from a fixed allowlist
# (HOME, PATH, TMPDIR, ...), so custom env vars are not inherited. Log into
# the working directory, which the runtime sets to the session workspace.
LOG = os.path.join(os.getcwd(), "fake-acp.log")
SESSION_ID = "fake-sess-1"
REPLY = "hello from fake grok"

_framing = {"lsp": False}


def log(line):
    try:
        with open(LOG, "a") as fh:
            fh.write(line + "\n")
    except Exception:
        pass


def write(obj):
    data = json.dumps(obj).encode()
    out = sys.stdout.buffer
    if _framing["lsp"]:
        out.write(b"Content-Length: " + str(len(data)).encode() + b"\r\n\r\n" + data)
    else:
        out.write(data + b"\n")
    out.flush()


def read_message():
    stdin = sys.stdin.buffer
    while True:
        line = stdin.readline()
        if not line:
            return None
        raw = line.strip()
        if not raw:
            continue
        if raw.lower().startswith(b"content-length:"):
            try:
                length = int(raw.split(b":", 1)[1].strip())
            except Exception:
                continue
            while True:
                header = stdin.readline()
                if not header or not header.strip():
                    break
            body = b""
            while len(body) < length:
                chunk = stdin.read(length - len(body))
                if not chunk:
                    break
                body += chunk
            _framing["lsp"] = True
            try:
                return json.loads(body)
            except Exception:
                continue
        try:
            return json.loads(raw)
        except Exception:
            continue


def prompt_text(params):
    prompt = params.get("prompt")
    if isinstance(prompt, str):
        return prompt
    parts = []
    for block in prompt or []:
        if isinstance(block, dict) and block.get("type") == "text":
            parts.append(str(block.get("text") or ""))
    return " ".join(parts)


def main():
    log("start")
    watchdog = threading.Timer(60.0, lambda: (log("watchdog"), os._exit(0)))
    watchdog.daemon = True
    watchdog.start()

    pending = None
    while True:
        msg = read_message()
        if msg is None:
            log("eof")
            return
        if not isinstance(msg, dict):
            continue
        method = msg.get("method") or ""
        mid = msg.get("id")
        params = msg.get("params") or {}
        log("recv " + method)

        if method == "initialize":
            write({"jsonrpc": "2.0", "id": mid, "result": {
                "protocolVersion": 1,
                "agentInfo": {"name": "fake-grok", "version": "0.0.1"},
                "authMethods": [],
                "agentCapabilities": {
                    "sessionCapabilities": {"resume": {}},
                    "mcpCapabilities": {"http": True, "sse": False},
                    "promptCapabilities": {"image": False, "audio": False, "embeddedContext": False},
                    "loadSession": False,
                },
            }})
        elif method == "session/new":
            log("session/new -> " + SESSION_ID)
            if mid is not None:
                write({"jsonrpc": "2.0", "id": mid, "result": {"sessionId": SESSION_ID}})
        elif method in ("session/resume", "session/load"):
            got = params.get("sessionId") or ""
            if got != SESSION_ID:
                log("resume-mismatch " + str(got))
                if mid is not None:
                    write({"jsonrpc": "2.0", "id": mid, "error": {
                        "code": -32602,
                        "message": "unknown session " + str(got),
                    }})
            else:
                log("resume-ok " + SESSION_ID + " via " + method)
                if mid is not None:
                    write({"jsonrpc": "2.0", "id": mid, "result": {}})
        elif method == "session/prompt":
            text = prompt_text(params)
            log("prompt " + text)
            if "hang" in text.lower():
                log("prompt-hang")
                pending = mid
                continue
            sid = params.get("sessionId") or SESSION_ID
            write({"jsonrpc": "2.0", "method": "session/update", "params": {
                "sessionId": sid,
                "update": {
                    "sessionUpdate": "agent_message_chunk",
                    "content": {"type": "text", "text": REPLY},
                },
            }})
            log("reply " + REPLY)
            if mid is not None:
                write({"jsonrpc": "2.0", "id": mid, "result": {"stopReason": "end_turn"}})
        elif method == "session/cancel":
            log("cancel-received")
            if pending is not None:
                pid = pending
                pending = None
                write({"jsonrpc": "2.0", "id": pid, "result": {"stopReason": "cancelled"}})
        else:
            if mid is not None:
                write({"jsonrpc": "2.0", "id": mid, "result": {}})


main()
`

func writeACPFakeCLI(t *testing.T, dir string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, "grok"), []byte(acpFakeScript), 0o755); err != nil {
		t.Fatalf("write fake grok CLI: %v", err)
	}
}

func acpFakeLog(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return ""
		}
		t.Fatalf("read fake ACP log: %v", err)
	}
	return string(b)
}

func acpFakeLogCount(t *testing.T, path, line string) int {
	t.Helper()
	n := 0
	for _, l := range strings.Split(acpFakeLog(t, path), "\n") {
		if strings.TrimSpace(l) == line {
			n++
		}
	}
	return n
}

func acpFakeWaitLog(t *testing.T, path, want string, timeout time.Duration) string {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for {
		got := acpFakeLog(t, path)
		if strings.Contains(got, want) {
			return got
		}
		if time.Now().After(deadline) {
			t.Fatalf("fake ACP log never contained %q within %s; log:\n%s", want, timeout, got)
		}
		time.Sleep(25 * time.Millisecond)
	}
}

func acpFakeTranscript(t *testing.T, n *Node, sessionID string) string {
	t.Helper()
	events, err := n.store.ListSessionEventsAfter(context.Background(), sessionID, 0)
	if err != nil {
		t.Fatalf("ListSessionEventsAfter(%s): %v", sessionID, err)
	}
	var sb strings.Builder
	for _, ev := range events {
		sb.WriteString(ev.EventType)
		sb.WriteString(" ")
		sb.WriteString(string(ev.Payload))
		sb.WriteString("\n")
	}
	return sb.String()
}

// TestACPRuntimeFakeGrokEndToEnd drives the real ACP runtime against a fake
// stdio `grok` CLI placed first on PATH, so no real agent can ever be started.
func TestACPRuntimeFakeGrokEndToEnd(t *testing.T) {
	py, err := exec.LookPath("python3")
	if err != nil {
		t.Skipf("python3 not available: %v", err)
	}

	fakeDir := t.TempDir()
	writeACPFakeCLI(t, fakeDir)
	workspace := t.TempDir()
	logPath := filepath.Join(workspace, "fake-acp.log")

	// fakeDir first: any `grok` lookup resolves to the fake CLI. python3 stays
	// reachable so the `#!/usr/bin/env python3` shebang keeps working.
	t.Setenv("PATH", fakeDir+string(os.PathListSeparator)+filepath.Dir(py))
	ctx := context.Background()
	n, err := NewNode(Config{RunnerID: "run_test", DataDir: t.TempDir(), WorkspaceDefault: workspace})
	if err != nil {
		t.Fatalf("NewNode: %v", err)
	}
	n.syncACPAgents(ctx, []acp.Config{{RunnerID: "run_test", AgentID: "grok", Enabled: true}})

	// 1) First turn: session/new + prompt, user and assistant text persisted.
	reply, err := n.ExecutePrompt(ctx, protocol.PromptPayload{
		SessionID:  "sess_test",
		ProviderID: "acp:grok",
		ModelID:    "default",
		Text:       "hi",
	}, "chat", true)
	if err != nil {
		t.Fatalf("first ExecutePrompt: %v", err)
	}
	if reply == nil || !strings.Contains(reply.PlainText(), acpFakeReply) {
		t.Fatalf("first reply missing fake agent text: %#v", reply)
	}

	rec, err := n.store.GetSession(ctx, "sess_test")
	if err != nil || rec == nil {
		t.Fatalf("GetSession(sess_test): rec=%#v err=%v", rec, err)
	}
	if rec.ProviderID != "acp:grok" {
		t.Fatalf("session provider = %q, want acp:grok", rec.ProviderID)
	}

	transcript := acpFakeTranscript(t, n, "sess_test")
	sawUser, sawAssistant := false, false
	for _, ev := range strings.Split(transcript, "\n") {
		if strings.Contains(ev, string(agent.EventMessageEnd)) && strings.Contains(ev, `"hi"`) {
			sawUser = true
		}
		if strings.Contains(ev, acpFakeReply) {
			sawAssistant = true
		}
	}
	if !sawUser {
		t.Fatalf("user message not persisted; transcript:\n%s", transcript)
	}
	if !sawAssistant {
		t.Fatalf("assistant message not persisted; transcript:\n%s", transcript)
	}

	log := acpFakeLog(t, logPath)
	if !strings.Contains(log, "recv initialize") || !strings.Contains(log, "session/new -> "+acpFakeSessionID) {
		t.Fatalf("fake CLI did not see initialize + session/new; log:\n%s", log)
	}

	// 2) Follow-up turn on the same Nex session must resume the same ACP session.
	reply2, err := n.ExecutePrompt(ctx, protocol.PromptPayload{
		SessionID:  "sess_test",
		ProviderID: "acp:grok",
		ModelID:    "default",
		Text:       "again",
	}, "chat", true)
	if err != nil {
		t.Fatalf("second ExecutePrompt: %v", err)
	}
	if reply2 == nil || !strings.Contains(reply2.PlainText(), acpFakeReply) {
		t.Fatalf("second reply missing fake agent text: %#v", reply2)
	}
	log = acpFakeLog(t, logPath)
	if !strings.Contains(log, "resume-ok "+acpFakeSessionID+" via session/resume") {
		t.Fatalf("follow-up turn did not resume the previous ACP session; log:\n%s", log)
	}
	if got := acpFakeLogCount(t, logPath, "session/new -> "+acpFakeSessionID); got != 1 {
		t.Fatalf("session/new called %d times, want 1; log:\n%s", got, log)
	}
	if transcript2 := acpFakeTranscript(t, n, "sess_test"); !strings.Contains(transcript2, "again") {
		t.Fatalf("follow-up user message not persisted; transcript:\n%s", transcript2)
	}

	// 3) A hanging prompt must be cancelled through session/cancel.
	hangCtx, cancel := context.WithCancel(ctx)
	errCh := make(chan error, 1)
	go func() {
		_, runErr := n.ExecutePrompt(hangCtx, protocol.PromptPayload{
			SessionID:  "sess_hang",
			ProviderID: "acp:grok",
			ModelID:    "default",
			Text:       "please hang",
		}, "chat", true)
		errCh <- runErr
	}()
	acpFakeWaitLog(t, logPath, "prompt-hang", 30*time.Second)
	cancel()
	select {
	case runErr := <-errCh:
		if runErr == nil {
			t.Fatal("cancelled hang prompt unexpectedly succeeded")
		}
	case <-time.After(30 * time.Second):
		t.Fatal("hang prompt did not return after cancel")
	}
	acpFakeWaitLog(t, logPath, "cancel-received", 10*time.Second)

	// 4) Read-only mode is refused without ever starting the CLI.
	startsBefore := acpFakeLogCount(t, logPath, "start")
	if _, err := n.ExecutePrompt(ctx, protocol.PromptPayload{
		SessionID:      "sess_ro",
		ProviderID:     "acp:grok",
		ModelID:        "default",
		Text:           "hi",
		PermissionMode: string(agent.PermissionReadOnly),
	}, "chat", true); err == nil || !strings.Contains(strings.ToLower(err.Error()), "read-only") {
		t.Fatalf("read-only ACP prompt should be rejected, got %v", err)
	}
	if startsAfter := acpFakeLogCount(t, logPath, "start"); startsAfter != startsBefore {
		t.Fatalf("read-only rejection started %d CLI process(es)", startsAfter-startsBefore)
	}

	// 5) Native /compact and /goal commands are rejected cleanly without spawning the CLI.
	startsBefore = acpFakeLogCount(t, logPath, "start")
	for _, cmdText := range []string{"/compact", "/goal finish feature"} {
		if _, err := n.ExecutePrompt(ctx, protocol.PromptPayload{
			SessionID:  "sess_cmd_" + strings.TrimPrefix(strings.Fields(cmdText)[0], "/"),
			ProviderID: "acp:grok",
			ModelID:    "default",
			Text:       cmdText,
		}, "chat", true); err == nil || !strings.Contains(err.Error(), "native Nex commands") {
			t.Fatalf("command %q should be rejected in ACP session, got %v", cmdText, err)
		}
	}
	if startsAfter := acpFakeLogCount(t, logPath, "start"); startsAfter != startsBefore {
		t.Fatalf("native command rejection started %d CLI process(es)", startsAfter-startsBefore)
	}

	// 6) Existing ACP session whose external binding was lost fails closed rather than opening a blank session.
	if err := n.store.SetKVSetting(ctx, "acp.session.sess_test", ""); err != nil {
		t.Fatalf("clear binding: %v", err)
	}
	startsBefore = acpFakeLogCount(t, logPath, "start")
	if _, err := n.ExecutePrompt(ctx, protocol.PromptPayload{
		SessionID:  "sess_test",
		ProviderID: "acp:grok",
		ModelID:    "default",
		Text:       "lost binding",
	}, "chat", true); err == nil || !strings.Contains(err.Error(), "missing session binding") {
		t.Fatalf("missing binding on existing ACP session should fail closed, got %v", err)
	}
	if startsAfter := acpFakeLogCount(t, logPath, "start"); startsAfter != startsBefore {
		t.Fatalf("missing binding rejection started %d CLI process(es)", startsAfter-startsBefore)
	}

	// 7) Disabling the agent fails closed, even for a session that already has a binding.
	n.syncACPAgents(ctx, []acp.Config{{RunnerID: "run_test", AgentID: "grok", Enabled: false}})
	startsBefore = acpFakeLogCount(t, logPath, "start")
	if _, err := n.ExecutePrompt(ctx, protocol.PromptPayload{
		SessionID:  "sess_test",
		ProviderID: "acp:grok",
		ModelID:    "default",
		Text:       "hi",
	}, "chat", true); err == nil || !strings.Contains(err.Error(), "not enabled") {
		t.Fatalf("disabled ACP agent should fail closed, got %v", err)
	}
	if startsAfter := acpFakeLogCount(t, logPath, "start"); startsAfter != startsBefore {
		t.Fatalf("disabled agent started %d CLI process(es)", startsAfter-startsBefore)
	}
}

// TestACPSubagentChildSessionEndToEnd verifies that pre-registered child sessions created by
// RunChildSession for an ACP role (`acp-grok`) start cleanly instead of tripping the
// existing-session missing-binding guard, while still failing closed if a binding is lost
// after events have been recorded.
func TestACPSubagentChildSessionEndToEnd(t *testing.T) {
	py, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("python3 not installed")
	}
	binDir := t.TempDir()
	writeACPFakeCLI(t, binDir)
	t.Setenv("PATH", binDir+string(os.PathListSeparator)+filepath.Dir(py))

	ws := t.TempDir()
	n, err := NewNode(Config{RunnerID: "run_test", DataDir: t.TempDir(), WorkspaceDefault: ws})
	if err != nil {
		t.Fatalf("NewNode: %v", err)
	}
	defer n.store.Close()

	ctx := context.Background()
	n.syncACPAgents(ctx, []acp.Config{{RunnerID: "run_test", AgentID: "grok", Enabled: true}})
	if err := n.store.UpsertAgentProfile(ctx, store.AgentProfile{
		Slug:        "acp-grok",
		DisplayName: "Grok Build (ACP)",
		ModelRef:    "acp:grok::default",
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := n.store.CreateOrUpdateSession(ctx, store.SessionRecord{
		ID:             "sess_parent",
		RunnerID:       "run_test",
		WorkspacePath:  ws,
		PermissionMode: string(agent.PermissionInteractive),
		Status:         "running",
	}); err != nil {
		t.Fatal(err)
	}

	wiring := &DefaultRuntimeWiring{node: n}
	summary, _, err := wiring.RunChildSession(ctx, "sess_sub_acp_1", subagent.SpawnRequest{
		ParentSessionID: "sess_parent",
		ParentDepth:     0,
		AgentType:       "acp-grok",
		Prompt:          "hello from parent",
		PermissionMode:  string(agent.PermissionInteractive),
	}, false, ws)
	if err != nil {
		t.Fatalf("ACP child session failed: %v", err)
	}
	if summary != acpFakeReply {
		t.Fatalf("unexpected child reply %q, want %q", summary, acpFakeReply)
	}

	// Clearing the ACP binding after turn 1 has recorded events must still fail closed.
	if err := n.store.SetKVSetting(ctx, "acp.session.sess_sub_acp_1", ""); err != nil {
		t.Fatal(err)
	}
	if _, err := n.ExecutePrompt(ctx, protocol.PromptPayload{
		SessionID:     "sess_sub_acp_1",
		RunnerID:      "run_test",
		WorkspacePath: ws,
		ProviderID:    "acp:grok",
		ModelID:       "default",
		Text:          "follow-up after lost binding",
	}, "subagent", false); err == nil || !strings.Contains(err.Error(), "missing session binding") {
		t.Fatalf("expected missing binding failure on child with prior events, got %v", err)
	}
}
