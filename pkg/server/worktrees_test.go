package server

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/coder/websocket"
	"github.com/nex-harness/nex/pkg/harness/worktree"
	"github.com/nex-harness/nex/pkg/protocol"
	"github.com/nex-harness/nex/pkg/store"
)

func TestWorktreeServerAPIsAndConfigSnapshot(t *testing.T) {
	ctx := context.Background()
	srv, ts, st := newTestServer(t, nil)

	// 1. Settings API & ConfigSnapshot sync
	setBody := `{
		"enabled": true,
		"default_base_ref_mode": "remote_head",
		"default_branch_mode": "branch",
		"branch_prefix": "feat/",
		"copy_ignored_files": true,
		"run_setup_hooks": true,
		"setup_timeout_sec": 120,
		"auto_cleanup_clean_on_exit": true,
		"auto_gc_enabled": true,
		"gc_max_count_per_runner": 15,
		"gc_idle_hours": 72,
		"gc_interval_hours": 4
	}`
	req, _ := http.NewRequest(http.MethodPut, ts.URL+"/api/v1/settings/worktrees", strings.NewReader(setBody))
	req.Header.Set("Authorization", "Bearer tok_wt")
	resp, err := http.DefaultClient.Do(req)
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("PUT worktree settings failed: err=%v status=%v", err, resp)
	}
	resp.Body.Close()

	snap, err := srv.buildConfigSnapshot(ctx, "run_wt")
	if err != nil || snap.WorktreeSettings == nil || snap.WorktreeSettings.BranchPrefix != "feat/" || snap.WorktreeSettings.GCMaxCountPerRunner != 15 {
		t.Fatalf("unexpected ConfigSnapshot.WorktreeSettings: %+v err=%v", snap.WorktreeSettings, err)
	}

	// 2. Connect mock runner backed by real worktree.Manager
	repoDir := filepath.Join(t.TempDir(), "demo-repo")
	_ = os.MkdirAll(repoDir, 0o755)
	runGitCmd := func(args ...string) {
		c := exec.Command("git", args...)
		c.Dir = repoDir
		if out, err := c.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, string(out))
		}
	}
	runGitCmd("init", "-b", "main")
	runGitCmd("config", "user.email", "test@nex.local")
	runGitCmd("config", "user.name", "Test")
	_ = os.WriteFile(filepath.Join(repoDir, "app.txt"), []byte("v1\n"), 0o644)
	runGitCmd("add", ".")
	runGitCmd("commit", "-m", "init")

	wtMgr := worktree.NewManager("run_wt", t.TempDir(), nil, nil)
	defer wtMgr.Close()
	wtMgr.UpdateConfig(worktree.ConfigFromSync(t.TempDir(), *snap.WorktreeSettings))

	wsURL := "ws" + strings.TrimPrefix(ts.URL, "http") + "/ws/runner"
	conn, _, err := websocket.Dial(ctx, wsURL, nil)
	if err != nil {
		t.Fatalf("dial runner ws: %v", err)
	}
	defer conn.Close(websocket.StatusNormalClosure, "bye")

	helloEnv, _ := protocol.NewEnvelope(protocol.TypeRunnerHello, protocol.RunnerHelloPayload{
		RunnerID:         "run_wt",
		Name:             "WT Runner",
		WorkspaceDefault: repoDir,
	})
	helloBytes, _ := json.Marshal(helloEnv)
	_ = conn.Write(ctx, websocket.MessageText, helloBytes)

	// Read welcome frame
	_, _, err = conn.Read(ctx)
	if err != nil {
		t.Fatalf("read welcome: %v", err)
	}

	// Runner pump handling TypeWorktreeReq
	pumpCtx, cancelPump := context.WithCancel(ctx)
	defer cancelPump()
	go func() {
		for {
			_, raw, err := conn.Read(pumpCtx)
			if err != nil {
				return
			}
			var env protocol.Envelope
			if json.Unmarshal(raw, &env) != nil {
				continue
			}
			if env.Type == protocol.TypeWorktreeReq {
				out, hErr := wtMgr.HandleRequest(pumpCtx, repoDir, env.Payload)
				var reply protocol.Envelope
				if hErr != nil {
					reply, _ = protocol.NewEnvelope(protocol.TypeError, map[string]string{"error": hErr.Error()})
				} else {
					reply, _ = protocol.NewEnvelope(protocol.TypeWorktreeResp, nil)
					reply.Payload = out
				}
				reply.ReplyTo = env.ID
				b, _ := json.Marshal(reply)
				_ = conn.Write(pumpCtx, websocket.MessageText, b)
			}
		}
	}()

	// Create session and create worktree attached to it
	_, _ = st.CreateOrUpdateSession(ctx, store.SessionRecord{
		ID:            "sess_wt1",
		RunnerID:      "run_wt",
		Title:         "WT Session",
		WorkspacePath: repoDir,
		ProjectPath:   repoDir,
	})

	createPayload, _ := json.Marshal(map[string]any{
		"runner_id":         "run_wt",
		"repo_path":         repoDir,
		"name":              "api-test",
		"attach_session_id": "sess_wt1",
	})
	reqCreate, _ := http.NewRequest(http.MethodPost, ts.URL+"/api/v1/worktrees", bytes.NewReader(createPayload))
	reqCreate.Header.Set("Authorization", "Bearer tok_wt")
	respCreate, err := http.DefaultClient.Do(reqCreate)
	if err != nil || respCreate.StatusCode != http.StatusCreated {
		t.Fatalf("POST /api/v1/worktrees failed: err=%v status=%v", err, respCreate)
	}
	var created store.WorktreeRecord
	_ = json.NewDecoder(respCreate.Body).Decode(&created)
	respCreate.Body.Close()

	if created.ID == "" || created.BranchName != "feat/api-test" {
		t.Fatalf("unexpected created worktree: %+v", created)
	}

	// Verify session was bound to the created worktree
	boundSess, err := st.GetSession(ctx, "sess_wt1")
	if err != nil || boundSess.WorktreeID != created.ID || boundSess.WorkspacePath != created.WorktreePath {
		t.Fatalf("session not bound to worktree: %+v err=%v", boundSess, err)
	}

	// Diff endpoint
	reqDiff, _ := http.NewRequest(http.MethodGet, ts.URL+"/api/v1/worktrees/"+created.ID+"/diff?mode=branch_vs_base", nil)
	reqDiff.Header.Set("Authorization", "Bearer tok_wt")
	respDiff, err := http.DefaultClient.Do(reqDiff)
	if err != nil || respDiff.StatusCode != http.StatusOK {
		t.Fatalf("GET diff failed: err=%v status=%v", err, respDiff)
	}
	respDiff.Body.Close()

	// Delete worktree cleanly and verify session unbinds back to repoDir
	reqDel, _ := http.NewRequest(http.MethodDelete, ts.URL+"/api/v1/worktrees/"+created.ID, nil)
	reqDel.Header.Set("Authorization", "Bearer tok_wt")
	respDel, err := http.DefaultClient.Do(reqDel)
	if err != nil || respDel.StatusCode != http.StatusOK {
		t.Fatalf("DELETE worktree failed: err=%v status=%v", err, respDel)
	}
	respDel.Body.Close()

	unboundSess, _ := st.GetSession(ctx, "sess_wt1")
	if unboundSess.WorktreeID != "" || unboundSess.WorkspacePath != created.RepoRootPath {
		t.Fatalf("expected session unbound back to repo root, got %+v", unboundSess)
	}

	// 3. ACP session protection on attach_session_id and handoff
	_, _ = st.CreateOrUpdateSession(ctx, store.SessionRecord{
		ID:            "sess_acp_local",
		RunnerID:      "run_wt",
		Title:         "ACP Local Session",
		WorkspacePath: repoDir,
		ProjectPath:   repoDir,
		ProviderID:    "acp:agy",
		ModelID:       "default",
	})

	// Attaching an existing ACP session to a new worktree must be rejected with 400
	attachACPPayload, _ := json.Marshal(map[string]any{
		"runner_id":         "run_wt",
		"repo_path":         repoDir,
		"name":              "acp-attach-blocked",
		"attach_session_id": "sess_acp_local",
	})
	reqAttachACP, _ := http.NewRequest(http.MethodPost, ts.URL+"/api/v1/worktrees", bytes.NewReader(attachACPPayload))
	reqAttachACP.Header.Set("Authorization", "Bearer tok_wt")
	respAttachACP, err := http.DefaultClient.Do(reqAttachACP)
	if err != nil || respAttachACP.StatusCode != http.StatusBadRequest {
		t.Fatalf("expected 400 attaching ACP session to worktree, got err=%v status=%v", err, respAttachACP)
	}
	respAttachACP.Body.Close()

	// In-place handoff (preserve_session=false) on an ACP session must be rejected with 400
	inPlacePayload, _ := json.Marshal(map[string]any{
		"direction": "to_worktree",
	})
	reqInPlace, _ := http.NewRequest(http.MethodPost, ts.URL+"/api/v1/sessions/sess_acp_local/handoff", bytes.NewReader(inPlacePayload))
	reqInPlace.Header.Set("Authorization", "Bearer tok_wt")
	respInPlace, err := http.DefaultClient.Do(reqInPlace)
	if err != nil || respInPlace.StatusCode != http.StatusBadRequest {
		t.Fatalf("expected 400 for in-place ACP handoff, got err=%v status=%v", err, respInPlace)
	}
	respInPlace.Body.Close()

	// Handoff with preserve_session=true creates the worktree (carrying dirty edits) without mutating the original ACP session
	_ = os.WriteFile(filepath.Join(repoDir, "dirty-acp.txt"), []byte("carry me\n"), 0o644)
	preservePayload, _ := json.Marshal(map[string]any{
		"direction":          "to_worktree",
		"name":               "acp-isolated",
		"carry_dirty":        true,
		"clean_source_dirty": true,
		"preserve_session":   true,
	})
	reqPreserve, _ := http.NewRequest(http.MethodPost, ts.URL+"/api/v1/sessions/sess_acp_local/handoff", bytes.NewReader(preservePayload))
	reqPreserve.Header.Set("Authorization", "Bearer tok_wt")
	respPreserve, err := http.DefaultClient.Do(reqPreserve)
	if err != nil || respPreserve.StatusCode != http.StatusOK {
		t.Fatalf("preserve_session ACP handoff failed: err=%v status=%v", err, respPreserve)
	}
	var acpToWT worktree.HandoffResult
	_ = json.NewDecoder(respPreserve.Body).Decode(&acpToWT)
	respPreserve.Body.Close()
	if !acpToWT.OK || !acpToWT.SessionPreserved || acpToWT.Worktree == nil || acpToWT.Worktree.ID == "" {
		t.Fatalf("unexpected ACP preserve_session handoff result: %+v", acpToWT)
	}
	if _, err := os.Stat(filepath.Join(acpToWT.Worktree.WorktreePath, "dirty-acp.txt")); err != nil {
		t.Fatalf("expected carried dirty file inside new worktree: %v", err)
	}
	// Original ACP session must remain bound to the original local workspace
	acpAfter, err := st.GetSession(ctx, "sess_acp_local")
	if err != nil || acpAfter.WorktreeID != "" || acpAfter.WorkspacePath != repoDir {
		t.Fatalf("original ACP session was unexpectedly mutated: %+v err=%v", acpAfter, err)
	}

	// Worktree-bound ACP session handoff to_local with preserve_session=true applies changes and keeps worktree + session intact
	_, _ = st.CreateOrUpdateSession(ctx, store.SessionRecord{
		ID:            "sess_acp_wt",
		RunnerID:      "run_wt",
		Title:         "ACP WT Session",
		WorkspacePath: acpToWT.Worktree.WorktreePath,
		WorktreeID:    acpToWT.Worktree.ID,
		ProjectPath:   repoDir,
		ProviderID:    "acp:agy",
		ModelID:       "default",
	})
	_ = os.WriteFile(filepath.Join(acpToWT.Worktree.WorktreePath, "from-wt.txt"), []byte("hello local\n"), 0o644)

	toLocalPreservePayload, _ := json.Marshal(map[string]any{
		"direction":        "to_local",
		"remove_after":     true, // must be suppressed when preserve_session=true
		"preserve_session": true,
	})
	reqToLocal, _ := http.NewRequest(http.MethodPost, ts.URL+"/api/v1/sessions/sess_acp_wt/handoff", bytes.NewReader(toLocalPreservePayload))
	reqToLocal.Header.Set("Authorization", "Bearer tok_wt")
	respToLocal, err := http.DefaultClient.Do(reqToLocal)
	if err != nil || respToLocal.StatusCode != http.StatusOK {
		t.Fatalf("preserve_session ACP to_local handoff failed: err=%v status=%v", err, respToLocal)
	}
	var acpToLocal worktree.HandoffResult
	_ = json.NewDecoder(respToLocal.Body).Decode(&acpToLocal)
	respToLocal.Body.Close()
	if !acpToLocal.OK || !acpToLocal.SessionPreserved || acpToLocal.WorkspacePath != acpToWT.Worktree.RepoRootPath {
		t.Fatalf("unexpected ACP to_local handoff result: %+v", acpToLocal)
	}
	if _, err := os.Stat(filepath.Join(acpToWT.Worktree.RepoRootPath, "from-wt.txt")); err != nil {
		t.Fatalf("expected worktree file applied to local repo: %v", err)
	}
	acpWTAfter, err := st.GetSession(ctx, "sess_acp_wt")
	if err != nil || acpWTAfter.WorktreeID != acpToWT.Worktree.ID || acpWTAfter.WorkspacePath != acpToWT.Worktree.WorktreePath {
		t.Fatalf("worktree ACP session was unexpectedly mutated on preserve_session to_local: %+v err=%v", acpWTAfter, err)
	}
	if _, err := os.Stat(acpToWT.Worktree.WorktreePath); err != nil {
		t.Fatalf("worktree directory should remain intact when preserve_session=true: %v", err)
	}

	// 4. External worktree deletion on disk (e.g. via chat shell `git worktree remove`) is cleaned up
	//    on GET /api/v1/worktrees?reconcile=1, dropping it from the list and unbinding bound sessions.
	runGitCmd("worktree", "remove", "--force", acpToWT.Worktree.WorktreePath)
	reqReconcile, _ := http.NewRequest(
		http.MethodGet,
		ts.URL+"/api/v1/worktrees?runner_id=run_wt&repo_root_path="+repoDir+"&reconcile=1",
		nil,
	)
	reqReconcile.Header.Set("Authorization", "Bearer tok_wt")
	respReconcile, err := http.DefaultClient.Do(reqReconcile)
	if err != nil || respReconcile.StatusCode != http.StatusOK {
		t.Fatalf("reconcile GET /api/v1/worktrees failed: err=%v status=%v", err, respReconcile)
	}
	var reconciledList []store.WorktreeRecord
	_ = json.NewDecoder(respReconcile.Body).Decode(&reconciledList)
	respReconcile.Body.Close()
	for _, item := range reconciledList {
		if item.ID == acpToWT.Worktree.ID {
			t.Fatalf("externally deleted worktree should not appear after reconcile, got %+v", reconciledList)
		}
	}
	unboundAfterReconcile, err := st.GetSession(ctx, "sess_acp_wt")
	if err != nil || unboundAfterReconcile.WorktreeID != "" || (unboundAfterReconcile.WorkspacePath != repoDir && unboundAfterReconcile.WorkspacePath != acpToWT.Worktree.RepoRootPath) {
		t.Fatalf("expected session unbound back to repo root after reconcile, got %+v err=%v", unboundAfterReconcile, err)
	}
}
