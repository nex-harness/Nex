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
}
