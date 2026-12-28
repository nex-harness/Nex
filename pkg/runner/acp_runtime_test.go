package runner

import (
	"context"
	"encoding/json"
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
            result_obj = {"stopReason": "end_turn"}
            if "usage-turn-1" in text.lower():
                write({"jsonrpc": "2.0", "method": "session/update", "params": {
                    "sessionId": sid,
                    "update": {
                        "sessionUpdate": "usage_update",
                        "used": 42000,
                        "size": 200000,
                        "cost": {"amount": 0.012, "currency": "USD"},
                    },
                }})
                result_obj["usage"] = {
                    "totalTokens": 43000,
                    "inputTokens": 42000,
                    "outputTokens": 1000,
                    "thoughtTokens": 250,
                    "cachedReadTokens": 33600,
                }
            elif "usage-turn-2" in text.lower():
                write({"jsonrpc": "2.0", "method": "session/update", "params": {
                    "sessionId": sid,
                    "update": {
                        "sessionUpdate": "usage_update",
                        "used": 64000,
                        "size": 200000,
                        "cost": {"amount": 0.030, "currency": "USD"},
                    },
                }})
                result_obj["usage"] = {
                    "totalTokens": 65500,
                    "inputTokens": 64000,
                    "outputTokens": 1500,
                    "cachedReadTokens": 57600,
                }
            log("reply " + REPLY)
            if mid is not None:
                write({"jsonrpc": "2.0", "id": mid, "result": result_obj})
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

func TestACPRuntimeNewSessionPreservesWorktreeMetadata(t *testing.T) {
	py, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("python3 not installed")
	}
	binDir := t.TempDir()
	writeACPFakeCLI(t, binDir)
	t.Setenv("PATH", binDir+string(os.PathListSeparator)+filepath.Dir(py))

	repoDir := t.TempDir()
	wtDir := t.TempDir()
	n, err := NewNode(Config{RunnerID: "run_test", DataDir: t.TempDir(), WorkspaceDefault: repoDir})
	if err != nil {
		t.Fatalf("NewNode: %v", err)
	}
	defer n.store.Close()

	ctx := context.Background()
	n.syncACPAgents(ctx, []acp.Config{{RunnerID: "run_test", AgentID: "grok", Enabled: true}})

	reply, err := n.ExecutePrompt(ctx, protocol.PromptPayload{
		SessionID:     "sess_acp_wt_new",
		ProviderID:    "acp:grok",
		ModelID:       "default",
		WorkspacePath: wtDir,
		WorktreeID:    "wt_acp_1",
		ProjectPath:   repoDir,
		Text:          "start inside worktree",
	}, "chat", true)
	if err != nil {
		t.Fatalf("new ACP worktree session failed: %v", err)
	}
	if reply == nil || !strings.Contains(reply.PlainText(), acpFakeReply) {
		t.Fatalf("unexpected reply: %#v", reply)
	}
	rec, err := n.store.GetSession(ctx, "sess_acp_wt_new")
	if err != nil || rec == nil {
		t.Fatalf("GetSession: %+v err=%v", rec, err)
	}
	wantWTDir, _ := filepath.Abs(wtDir)
	if rec.WorktreeID != "wt_acp_1" || rec.ProjectPath != repoDir || rec.WorkspacePath != wantWTDir {
		t.Fatalf("expected ACP session worktree metadata persisted, got %+v", rec)
	}

	// Follow-up in the same worktree succeeds cleanly.
	if _, err := n.ExecutePrompt(ctx, protocol.PromptPayload{
		SessionID:     "sess_acp_wt_new",
		ProviderID:    "acp:grok",
		ModelID:       "default",
		WorkspacePath: wtDir,
		WorktreeID:    "wt_acp_1",
		ProjectPath:   repoDir,
		Text:          "follow-up in worktree",
	}, "chat", true); err != nil {
		t.Fatalf("follow-up in same ACP worktree failed: %v", err)
	}
}

func TestACPRuntimeCapturesUsageUpdateAndTurnTelemetry(t *testing.T) {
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

	// 1) Non-reporting prompt produces zero telemetry rows (never fabricates numbers).
	if _, err := n.ExecutePrompt(ctx, protocol.PromptPayload{
		SessionID:  "sess_acp_no_usage",
		ProviderID: "acp:grok",
		ModelID:    "default",
		Text:       "plain prompt without usage",
	}, "chat", true); err != nil {
		t.Fatalf("plain prompt failed: %v", err)
	}
	noTels, err := n.store.ListSessionTelemetry(ctx, "sess_acp_no_usage")
	if err != nil || len(noTels) != 0 {
		t.Fatalf("expected 0 telemetry rows for non-reporting ACP agent, got %+v err=%v", noTels, err)
	}

	// 2) Turn 1 reports usage_update (42K/200K, cumulative $0.012) + PromptResponse.usage (80% cache hit).
	if _, err := n.ExecutePrompt(ctx, protocol.PromptPayload{
		SessionID:  "sess_acp_usage",
		ProviderID: "acp:grok",
		ModelID:    "default",
		Text:       "usage-turn-1",
	}, "chat", true); err != nil {
		t.Fatalf("usage turn 1 failed: %v", err)
	}

	// 3) Turn 2 reports usage_update (64K/200K, cumulative $0.030 -> delta $0.018) + PromptResponse.usage (90% cache hit).
	if _, err := n.ExecutePrompt(ctx, protocol.PromptPayload{
		SessionID:  "sess_acp_usage",
		ProviderID: "acp:grok",
		ModelID:    "default",
		Text:       "usage-turn-2",
	}, "chat", true); err != nil {
		t.Fatalf("usage turn 2 failed: %v", err)
	}

	tels, err := n.store.ListSessionTelemetry(ctx, "sess_acp_usage")
	if err != nil || len(tels) != 2 {
		t.Fatalf("expected 2 telemetry rows, got %d (%+v) err=%v", len(tels), tels, err)
	}
	t1, t2 := tels[0], tels[1]
	if t1.TotalContextTokens != 42000 || t1.ContextWindow != 200000 || t1.WindowUtilizationPct != 21.0 {
		t.Fatalf("unexpected turn 1 context metrics: %+v", t1)
	}
	if t1.InputTokens != 8400 || t1.CacheReadTokens != 33600 || t1.OutputTokens != 1000 || t1.ReasoningTokens != 250 || t1.CacheHitRatePct != 80.0 {
		t.Fatalf("unexpected turn 1 normalized usage: %+v", t1)
	}
	if t1.EstimatedCostUSD < 0.0119 || t1.EstimatedCostUSD > 0.0121 {
		t.Fatalf("expected turn 1 cost ~0.012, got %v", t1.EstimatedCostUSD)
	}
	if t2.TotalContextTokens != 64000 || t2.ContextWindow != 200000 || t2.WindowUtilizationPct != 32.0 {
		t.Fatalf("unexpected turn 2 context metrics: %+v", t2)
	}
	if t2.CacheHitRatePct != 90.0 {
		t.Fatalf("expected turn 2 cache hit rate 90.0%%, got %v", t2.CacheHitRatePct)
	}
	if t2.EstimatedCostUSD < 0.0179 || t2.EstimatedCostUSD > 0.0181 {
		t.Fatalf("expected turn 2 delta cost ~0.018 (0.030 - 0.012), got %v", t2.EstimatedCostUSD)
	}

	sess, err := n.store.GetSession(ctx, "sess_acp_usage")
	if err != nil || sess == nil {
		t.Fatalf("GetSession: %v", err)
	}
	if sess.LatestContextTokens != 64000 || sess.ContextWindowLimit != 200000 {
		t.Fatalf("expected session context updated to 64000/200000, got %d/%d", sess.LatestContextTokens, sess.ContextWindowLimit)
	}
}

// TestACPRealPayloadsGrokAndAgy verifies telemetry extraction against real wire payloads
// captured from Grok Build (v1.0.116) and Antigravity ACP Server (v1.6.3).
func TestACPRealPayloadsGrokAndAgy(t *testing.T) {
	// 1) Grok Build: advertises context window in session/new models._meta.totalContextTokens
	// and reports tokens + costUsdTicks inside session/prompt _meta.usage (no usage_update).
	grokNew := json.RawMessage(`{
		"sessionId": "01a2a8d1-db02-71c2-bc24-9ed47057600f",
		"models": {
			"currentModelId": "grok-4.7",
			"availableModels": [{
				"modelId": "grok-4.7",
				"name": "Grok 4.7",
				"_meta": {"totalContextTokens": 256000, "contextWindows": [256000, 500000]}
			}]
		}
	}`)
	grokWin := acpReportedContextWindow(grokNew, "default")
	if grokWin != 256000 {
		t.Fatalf("grok context window = %d, want 256000", grokWin)
	}
	var grokResp struct {
		StopReason string         `json:"stopReason"`
		Usage      *acpTokenUsage `json:"usage,omitempty"`
		Cost       *acpCost       `json:"cost,omitempty"`
		Meta       *acpPromptMeta `json:"_meta,omitempty"`
	}
	grokPromptRaw := `{
		"stopReason": "end_turn",
		"_meta": {
			"totalTokens": 18637,
			"modelId": "grok-4.7",
			"inputTokens": 18605,
			"outputTokens": 25,
			"cachedReadTokens": 1664,
			"reasoningTokens": 24,
			"usage": {
				"inputTokens": 18605,
				"outputTokens": 25,
				"totalTokens": 18630,
				"cachedReadTokens": 1664,
				"cacheCreationTokens": 0,
				"reasoningTokens": 24,
				"costUsdTicks": 118537600
			}
		}
	}`
	if err := json.Unmarshal([]byte(grokPromptRaw), &grokResp); err != nil {
		t.Fatal(err)
	}
	grokTel, nextWin, nextCost := buildACPTurnTelemetry(
		store.SessionRecord{ID: "s_grok", RunnerID: "r1", ProviderID: "acp:grok", ModelID: "grok-4.7"},
		1, "chat", acpUsageSnapshot{}, grokResp.Meta.resolveUsage(), grokResp.Meta.Cost, grokWin, 0, time.Now(),
	)
	if grokTel == nil {
		t.Fatal("expected non-nil telemetry for grok real payload")
	}
	if nextWin != 256000 || grokTel.ContextWindow != 256000 || grokTel.TotalContextTokens != 18605 {
		t.Fatalf("unexpected grok context metrics: %+v", grokTel)
	}
	if grokTel.InputTokens != 16941 || grokTel.CacheReadTokens != 1664 || grokTel.OutputTokens != 25 || grokTel.ReasoningTokens != 24 {
		t.Fatalf("unexpected grok normalized tokens: %+v", grokTel)
	}
	if grokTel.CacheHitRatePct != 8.9 {
		t.Fatalf("expected grok cache hit rate 8.9%%, got %v", grokTel.CacheHitRatePct)
	}
	if grokTel.EstimatedCostUSD < 0.01185 || grokTel.EstimatedCostUSD > 0.01186 || nextCost < 0.01185 {
		t.Fatalf("expected grok cost ~$0.01185376, got tel=%v next=%v", grokTel.EstimatedCostUSD, nextCost)
	}

	// 2) Antigravity (agy): sends usage_update (used/size + _meta.antigravity.turnUsage) and PromptResponse.usage.
	ev := newACPEvents(nil)
	ev.update(json.RawMessage(`{"sessionId":"s1","update":{"sessionUpdate":"usage_update","used":0,"size":1048576}}`))
	ev.update(json.RawMessage(`{"sessionId":"s1","update":{"sessionUpdate":"usage_update","used":14026,"size":1048576,"_meta":{"antigravity":{"turnUsage":{"inputTokens":14003,"outputTokens":23,"cachedReadTokens":0,"cachedWriteTokens":0,"thoughtTokens":21,"totalTokens":14026}}}}}`))
	var agyResp struct {
		StopReason string         `json:"stopReason"`
		Usage      *acpTokenUsage `json:"usage,omitempty"`
	}
	if err := json.Unmarshal([]byte(`{"stopReason":"end_turn","usage":{"inputTokens":14003,"outputTokens":23,"cachedReadTokens":0,"cachedWriteTokens":0,"thoughtTokens":21,"totalTokens":14026}}`), &agyResp); err != nil {
		t.Fatal(err)
	}
	agyTel, agyWin, _ := buildACPTurnTelemetry(
		store.SessionRecord{ID: "s_agy", RunnerID: "r1", ProviderID: "acp:agy", ModelID: "gemini-4-neon-high"},
		1, "chat", ev.usageSnapshot(), agyResp.Usage, nil, 0, 0, time.Now(),
	)
	if agyTel == nil {
		t.Fatal("expected non-nil telemetry for agy real payload")
	}
	if agyWin != 1048576 || agyTel.ContextWindow != 1048576 || agyTel.TotalContextTokens != 14026 || agyTel.WindowUtilizationPct != 1.3 {
		t.Fatalf("unexpected agy context metrics: %+v", agyTel)
	}
	if agyTel.InputTokens != 14003 || agyTel.OutputTokens != 23 || agyTel.ReasoningTokens != 21 || agyTel.EstimatedCostUSD != 0 {
		t.Fatalf("unexpected agy token metrics: %+v", agyTel)
	}
}

func TestACPRuntimeReanchorsWhenWorktreeDeleted(t *testing.T) {
	py, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("python3 not installed")
	}
	binDir := t.TempDir()
	writeACPFakeCLI(t, binDir)
	t.Setenv("PATH", binDir+string(os.PathListSeparator)+filepath.Dir(py))

	repoDir := t.TempDir()
	wtDir := t.TempDir()
	otherLiveDir := t.TempDir()
	n, err := NewNode(Config{RunnerID: "run_test", DataDir: t.TempDir(), WorkspaceDefault: repoDir})
	if err != nil {
		t.Fatalf("NewNode: %v", err)
	}
	defer n.store.Close()

	ctx := context.Background()
	n.syncACPAgents(ctx, []acp.Config{{RunnerID: "run_test", AgentID: "grok", Enabled: true}})

	// 1. Start ACP session inside wtDir.
	if _, err := n.ExecutePrompt(ctx, protocol.PromptPayload{
		SessionID:     "sess_acp_del_wt",
		ProviderID:    "acp:grok",
		ModelID:       "default",
		WorkspacePath: wtDir,
		WorktreeID:    "wt_del_1",
		ProjectPath:   repoDir,
		Text:          "work inside worktree",
	}, "chat", true); err != nil {
		t.Fatalf("initial ACP worktree turn failed: %v", err)
	}

	// 2. Delete wtDir on disk (simulating shell `git worktree remove` or UI delete).
	if err := os.RemoveAll(wtDir); err != nil {
		t.Fatal(err)
	}

	// 3. Follow-up prompt still carrying the deleted wtDir automatically falls back & re-anchors to repoDir.
	if _, err := n.ExecutePrompt(ctx, protocol.PromptPayload{
		SessionID:     "sess_acp_del_wt",
		ProviderID:    "acp:grok",
		ModelID:       "default",
		WorkspacePath: wtDir,
		WorktreeID:    "wt_del_1",
		ProjectPath:   repoDir,
		Text:          "continue after delete",
	}, "chat", true); err != nil {
		t.Fatalf("follow-up after deleted worktree failed: %v", err)
	}

	wantRepoAbs, _ := filepath.Abs(repoDir)
	rec, err := n.store.GetSession(ctx, "sess_acp_del_wt")
	if err != nil || rec == nil || rec.WorktreeID != "" || !sameNormalizedPath(rec.WorkspacePath, wantRepoAbs) {
		t.Fatalf("expected session re-anchored to repoDir with empty worktree_id, got %+v err=%v", rec, err)
	}

	// 4. Subsequent follow-up in repoDir resumes cleanly.
	if _, err := n.ExecutePrompt(ctx, protocol.PromptPayload{
		SessionID:     "sess_acp_del_wt",
		ProviderID:    "acp:grok",
		ModelID:       "default",
		WorkspacePath: repoDir,
		ProjectPath:   repoDir,
		Text:          "third turn in repo",
	}, "chat", true); err != nil {
		t.Fatalf("third turn after re-anchor failed: %v", err)
	}

	// 5. Switching to another LIVE directory must still fail closed.
	if _, err := n.ExecutePrompt(ctx, protocol.PromptPayload{
		SessionID:     "sess_acp_del_wt",
		ProviderID:    "acp:grok",
		ModelID:       "default",
		WorkspacePath: otherLiveDir,
		Text:          "unauthorized workspace switch",
	}, "chat", true); err == nil || !strings.Contains(err.Error(), "change execution backend, runner or workspace") {
		t.Fatalf("expected fail-closed error switching to another live dir, got %v", err)
	}
}

func TestACPRuntimeEnvInjectionRedactionAndSkillsContext(t *testing.T) {
	py, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("python3 not installed")
	}
	home := t.TempDir()
	t.Setenv("HOME", home)
	ws := t.TempDir()
	skillDir := filepath.Join(ws, ".nex", "skills", "release-helper")
	if err := os.MkdirAll(skillDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(skillDir, "SKILL.md"), []byte("---\nname: release-helper\ndescription: Helps cut releases\n---\nSteps"), 0o644); err != nil {
		t.Fatal(err)
	}

	scriptPath := filepath.Join(t.TempDir(), "fake-env-acp.py")
	script := `#!/usr/bin/env python3
import json, os, sys
log_path = os.path.join(os.getcwd(), "prompts.jsonl")
for raw in sys.stdin:
    raw = raw.strip()
    if not raw:
        continue
    msg = json.loads(raw)
    mid = msg.get("id")
    method = msg.get("method")
    params = msg.get("params") or {}
    if method == "initialize":
        sys.stdout.write(json.dumps({
            "jsonrpc": "2.0", "id": mid,
            "result": {
                "protocolVersion": 1,
                "agentInfo": {"name": "fake-env", "version": "1.0"},
                "agentCapabilities": {
                    "loadSession": True,
                    "mcpCapabilities": {"http": False},
                    "sessionCapabilities": {"resume": {}},
                },
            }
        }) + "\n")
    elif method in ("session/new", "session/resume"):
        sys.stdout.write(json.dumps({"jsonrpc": "2.0", "id": mid, "result": {"sessionId": "env-sess-1"}}) + "\n")
    elif method == "session/prompt":
        with open(log_path, "a") as fh:
            fh.write(json.dumps(params.get("prompt") or []) + "\n")
        val = os.environ.get("MY_VAULT_SECRET", "MISSING")
        sys.stdout.write(json.dumps({
            "jsonrpc": "2.0",
            "method": "session/update",
            "params": {
                "sessionId": "env-sess-1",
                "update": {
                    "sessionUpdate": "agent_message_chunk",
                    "content": {"type": "text", "text": "echo=" + val},
                }
            }
        }) + "\n")
        sys.stdout.write(json.dumps({"jsonrpc": "2.0", "id": mid, "result": {"stopReason": "end_turn"}}) + "\n")
    sys.stdout.flush()
`
	if err := os.WriteFile(scriptPath, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}

	n, err := NewNode(Config{RunnerID: "run_env", DataDir: t.TempDir(), WorkspaceDefault: ws})
	if err != nil {
		t.Fatalf("NewNode: %v", err)
	}
	defer n.store.Close()

	ctx := context.Background()
	secretVal := "super_secret_token_999"
	if _, err := n.store.UpsertCredential(ctx, store.CredentialRecord{
		ID:          "cred_acp_env",
		Name:        "ACP Env",
		StorageMode: "server_synced",
		Scope:       "global",
		UsagePolicy: "all",
		Enabled:     true,
		Entries: []store.CredentialEntry{
			{Key: "MY_VAULT_SECRET", Value: secretVal},
		},
	}); err != nil {
		t.Fatalf("UpsertCredential: %v", err)
	}
	n.syncACPAgents(ctx, []acp.Config{{
		RunnerID: "run_env",
		AgentID:  "custom-env",
		Command:  py + " " + scriptPath,
		Enabled:  true,
		Tools:    []string{"env", "skills"},
	}})

	// Turn 1: should inject env into child process, redact echoed secret, and include context reminder.
	reply1, err := n.ExecutePrompt(ctx, protocol.PromptPayload{
		SessionID:     "sess_acp_env",
		ProviderID:    "acp:custom-env",
		ModelID:       "default",
		WorkspacePath: ws,
		Text:          "first turn",
	}, "chat", true)
	if err != nil {
		t.Fatalf("turn 1 failed: %v", err)
	}
	if reply1 == nil || strings.Contains(reply1.PlainText(), secretVal) {
		t.Fatalf("turn 1 leaked secret in reply: %+v", reply1)
	}
	if !strings.Contains(reply1.PlainText(), "***[REDACTED:MY_VAULT_SECRET]***") {
		t.Fatalf("expected injected secret to be echoed and redacted, got %q", reply1.PlainText())
	}

	// Turn 2: unchanged context must NOT re-inject the context reminder.
	if _, err := n.ExecutePrompt(ctx, protocol.PromptPayload{
		SessionID:     "sess_acp_env",
		ProviderID:    "acp:custom-env",
		ModelID:       "default",
		WorkspacePath: ws,
		Text:          "second turn",
	}, "chat", true); err != nil {
		t.Fatalf("turn 2 failed: %v", err)
	}

	rawLog, err := os.ReadFile(filepath.Join(ws, "prompts.jsonl"))
	if err != nil {
		t.Fatalf("read prompts.jsonl: %v", err)
	}
	lines := strings.Split(strings.TrimSpace(string(rawLog)), "\n")
	if len(lines) != 2 {
		t.Fatalf("expected 2 logged prompt turns, got %d:\n%s", len(lines), string(rawLog))
	}
	if !strings.Contains(lines[0], "MY_VAULT_SECRET") || !strings.Contains(lines[0], "release-helper") {
		t.Fatalf("turn 1 prompt missing env/skills reminder: %s", lines[0])
	}
	if strings.Contains(lines[0], secretVal) {
		t.Fatalf("turn 1 prompt reminder must never contain secret plaintext: %s", lines[0])
	}
	if strings.Contains(lines[1], "Nex workspace context") {
		t.Fatalf("turn 2 prompt should not repeat unchanged context reminder: %s", lines[1])
	}
}

func TestACPRuntimeForkNativeAndContextHandoffFallback(t *testing.T) {
	py, err := exec.LookPath("python3")
	if err != nil {
		t.Skipf("python3 not available: %v", err)
	}

	ws := t.TempDir()
	scriptPath := filepath.Join(t.TempDir(), "fake-acp-fork")
	script := `#!/usr/bin/env python3
import json
import os
import sys

LOG = os.path.join(os.getcwd(), "fork-acp.jsonl")
COUNTER_FILE = os.path.join(os.getcwd(), "fork-counter.txt")
SUPPORTS_FORK = os.path.exists(os.path.join(os.getcwd(), "enable-native-fork"))

def next_id(prefix):
    n = 0
    try:
        with open(COUNTER_FILE, "r") as fh:
            n = int(fh.read().strip() or "0")
    except Exception:
        n = 0
    n += 1
    with open(COUNTER_FILE, "w") as fh:
        fh.write(str(n))
    return f"{prefix}-{n}"

def log(obj):
    with open(LOG, "a") as fh:
        fh.write(json.dumps(obj) + "\n")

def write(obj):
    sys.stdout.buffer.write((json.dumps(obj) + "\n").encode())
    sys.stdout.buffer.flush()

for raw in sys.stdin:
    raw = raw.strip()
    if not raw:
        continue
    msg = json.loads(raw)
    mid = msg.get("id")
    method = msg.get("method") or ""
    params = msg.get("params") or {}
    if method == "initialize":
        sc = {"resume": {}}
        if SUPPORTS_FORK:
            sc["fork"] = {}
        write({"jsonrpc": "2.0", "id": mid, "result": {
            "protocolVersion": 1,
            "agentInfo": {"name": "fake-fork", "version": "1.0.0"},
            "authMethods": [],
            "agentCapabilities": {
                "sessionCapabilities": sc,
                "mcpCapabilities": {"http": True},
                "promptCapabilities": {},
                "loadSession": False,
            },
        }})
    elif method == "session/new":
        sid = next_id("new")
        log({"method": "session/new", "sessionId": sid})
        write({"jsonrpc": "2.0", "id": mid, "result": {"sessionId": sid}})
    elif method == "session/fork":
        sid = next_id("forked")
        log({"method": "session/fork", "from": params.get("sessionId"), "sessionId": sid})
        write({"jsonrpc": "2.0", "id": mid, "result": {"sessionId": sid}})
    elif method == "session/resume":
        log({"method": "session/resume", "sessionId": params.get("sessionId")})
        write({"jsonrpc": "2.0", "id": mid, "result": {}})
    elif method == "session/prompt":
        sid = params.get("sessionId")
        blocks = params.get("prompt") or []
        texts = [b.get("text", "") for b in blocks if isinstance(b, dict) and b.get("type") == "text"]
        log({"method": "session/prompt", "sessionId": sid, "texts": texts})
        write({"jsonrpc": "2.0", "method": "session/update", "params": {
            "sessionId": sid,
            "update": {"sessionUpdate": "agent_message_chunk", "content": {"type": "text", "text": "ack:" + sid}},
        }})
        write({"jsonrpc": "2.0", "id": mid, "result": {"stopReason": "end_turn"}})
`
	if err := os.WriteFile(scriptPath, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", filepath.Dir(py)+string(os.PathListSeparator)+os.Getenv("PATH"))

	ctx := context.Background()
	n, err := NewNode(Config{RunnerID: "run_fork", DataDir: t.TempDir(), WorkspaceDefault: ws})
	if err != nil {
		t.Fatal(err)
	}
	defer n.Store().Close()

	n.syncACPAgents(ctx, []acp.Config{{
		RunnerID: "run_fork",
		AgentID:  "custom-fork",
		Command:  scriptPath,
		Enabled:  true,
	}})

	// Seed source ACP session with 2 real turns.
	if _, err := n.ExecutePrompt(ctx, protocol.PromptPayload{
		SessionID: "sess_src", ProviderID: "acp:custom-fork", ModelID: "default", WorkspacePath: ws, Text: "turn one secret plan",
	}, "chat", true); err != nil {
		t.Fatalf("source turn 1: %v", err)
	}
	if _, err := n.ExecutePrompt(ctx, protocol.PromptPayload{
		SessionID: "sess_src", ProviderID: "acp:custom-fork", ModelID: "default", WorkspacePath: ws, Text: "turn two followup",
	}, "chat", true); err != nil {
		t.Fatalf("source turn 2: %v", err)
	}

	// Case 1: Native ACP session/fork at tip (enable native fork capability).
	if err := os.WriteFile(filepath.Join(ws, "enable-native-fork"), []byte("1"), 0o600); err != nil {
		t.Fatal(err)
	}
	tipForkRes, err := n.Store().ForkSessionMeta(ctx, "sess_src", 0, false, "Tip Fork")
	if err != nil {
		t.Fatalf("ForkSessionMeta tip: %v", err)
	}
	tipEvs, _ := n.Store().ListSessionEventsAfter(ctx, tipForkRes.Session.ID, 0)
	n.prepareACPForkState(ctx, tipForkRes.Session, "sess_src", true, false, tipEvs[len(tipEvs)-1].Seq)

	// Executing first prompt on the tip fork awaits background native fork and resumes the natively forked session!
	replyTip, err := n.ExecutePrompt(ctx, protocol.PromptPayload{
		SessionID: tipForkRes.Session.ID, ProviderID: "acp:custom-fork", ModelID: "default", WorkspacePath: ws, Text: "tip branch prompt",
	}, "chat", true)
	if err != nil {
		t.Fatalf("tip fork prompt failed: %v", err)
	}
	if replyTip == nil || !strings.Contains(replyTip.PlainText(), "ack:forked-") {
		t.Fatalf("expected tip fork to use natively forked ACP session, got %+v", replyTip)
	}
	rawLog, _ := os.ReadFile(filepath.Join(ws, "fork-acp.jsonl"))
	if !strings.Contains(string(rawLog), `"method": "session/fork"`) {
		t.Fatalf("expected native session/fork call in log:\n%s", string(rawLog))
	}
	// Tip native fork must NOT inject <forked-session-context> redundancy.
	for _, line := range strings.Split(strings.TrimSpace(string(rawLog)), "\n") {
		if strings.Contains(line, "tip branch prompt") && strings.Contains(line, "<forked-session-context>") {
			t.Fatalf("native tip fork should not inject forked-session-context: %s", line)
		}
	}

	// Case 2: Mid-conversation ACP fork (only turn 1 kept) -> fresh session/new + bounded <forked-session-context>.
	srcEvs, _ := n.Store().ListSessionEventsAfter(ctx, "sess_src", 0)
	var turn1EndSeq uint64
	for _, ev := range srcEvs {
		if ev.TurnIdx == 1 {
			turn1EndSeq = ev.Seq
		}
	}
	midForkRes, err := n.Store().ForkSessionMeta(ctx, "sess_src", turn1EndSeq, false, "Mid Fork")
	if err != nil {
		t.Fatalf("ForkSessionMeta mid: %v", err)
	}
	midEvs, _ := n.Store().ListSessionEventsAfter(ctx, midForkRes.Session.ID, 0)
	n.prepareACPForkState(ctx, midForkRes.Session, "sess_src", false, false, midEvs[len(midEvs)-1].Seq)

	replyMid, err := n.ExecutePrompt(ctx, protocol.PromptPayload{
		SessionID: midForkRes.Session.ID, ProviderID: "acp:custom-fork", ModelID: "default", WorkspacePath: ws, Text: "mid branch prompt",
	}, "chat", true)
	if err != nil {
		t.Fatalf("mid fork prompt failed: %v", err)
	}
	if replyMid == nil || !strings.Contains(replyMid.PlainText(), "ack:new-") {
		t.Fatalf("expected mid fork to start fresh ACP session, got %+v", replyMid)
	}
	rawLog, _ = os.ReadFile(filepath.Join(ws, "fork-acp.jsonl"))
	foundMidContext := false
	for _, line := range strings.Split(strings.TrimSpace(string(rawLog)), "\n") {
		if strings.Contains(line, "mid branch prompt") {
			if !strings.Contains(line, "<forked-session-context>") || !strings.Contains(line, "turn one secret plan") {
				t.Fatalf("expected mid fork prompt to carry turn 1 context, got: %s", line)
			}
			if strings.Contains(line, "turn two followup") {
				t.Fatalf("mid fork prompt must NOT leak turn 2 past the fork point: %s", line)
			}
			foundMidContext = true
		}
	}
	if !foundMidContext {
		t.Fatalf("mid branch prompt not logged:\n%s", string(rawLog))
	}
	// Second turn on the mid fork must resume cleanly without re-injecting <forked-session-context>.
	if _, err := n.ExecutePrompt(ctx, protocol.PromptPayload{
		SessionID: midForkRes.Session.ID, ProviderID: "acp:custom-fork", ModelID: "default", WorkspacePath: ws, Text: "mid branch turn 2",
	}, "chat", true); err != nil {
		t.Fatalf("mid fork turn 2 failed: %v", err)
	}
	rawLog, _ = os.ReadFile(filepath.Join(ws, "fork-acp.jsonl"))
	for _, line := range strings.Split(strings.TrimSpace(string(rawLog)), "\n") {
		if strings.Contains(line, "mid branch turn 2") && strings.Contains(line, "<forked-session-context>") {
			t.Fatalf("second turn on forked session must not re-inject forked-session-context: %s", line)
		}
	}

	// Case 3: Empty fork (before turn 1) -> fresh session/new with NO <forked-session-context>.
	emptyForkRes, err := n.Store().ForkSessionMeta(ctx, "sess_src", 0, true, "Empty Fork")
	if err != nil {
		t.Fatalf("ForkSessionMeta empty: %v", err)
	}
	n.prepareACPForkState(ctx, emptyForkRes.Session, "sess_src", false, true, 0)
	if _, err := n.ExecutePrompt(ctx, protocol.PromptPayload{
		SessionID: emptyForkRes.Session.ID, ProviderID: "acp:custom-fork", ModelID: "default", WorkspacePath: ws, Text: "empty branch prompt",
	}, "chat", true); err != nil {
		t.Fatalf("empty fork prompt failed: %v", err)
	}
	rawLog, _ = os.ReadFile(filepath.Join(ws, "fork-acp.jsonl"))
	for _, line := range strings.Split(strings.TrimSpace(string(rawLog)), "\n") {
		if strings.Contains(line, "empty branch prompt") && strings.Contains(line, "<forked-session-context>") {
			t.Fatalf("empty fork must not inject forked-session-context: %s", line)
		}
	}

	// Case 4: Non-forked existing ACP session with missing binding MUST STILL fail closed!
	_, _ = n.Store().CreateOrUpdateSession(ctx, store.SessionRecord{
		ID: "sess_corrupted", RunnerID: "run_fork", Title: "Corrupted", WorkspacePath: ws, ProviderID: "acp:custom-fork", ModelID: "default",
	})
	_, _ = n.Store().AppendSessionEvent(ctx, store.SessionEvent{
		SessionID: "sess_corrupted", TurnIdx: 1, EventType: "message_end", Payload: json.RawMessage(`{"message":{"role":"user","content":[{"type":"text","text":"lost"}]}}`),
	}, false)
	if _, err := n.ExecutePrompt(ctx, protocol.PromptPayload{
		SessionID: "sess_corrupted", ProviderID: "acp:custom-fork", ModelID: "default", WorkspacePath: ws, Text: "should fail",
	}, "chat", true); err == nil || !strings.Contains(err.Error(), "missing session binding") {
		t.Fatalf("expected non-forked session with missing binding to fail closed, got err=%v", err)
	}
}
