package store

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"
)

func TestOpenMigratesLegacySessionsWithoutWorktreeColumns(t *testing.T) {
	dir := t.TempDir()
	// Simulate a pre-worktree main.db and archive.db where sessions lacks worktree_id & project_path.
	for _, pair := range []struct {
		file string
		sql  string
	}{
		{
			file: "main.db",
			sql: `CREATE TABLE sessions (
				id TEXT PRIMARY KEY,
				runner_id TEXT NOT NULL,
				parent_session_id TEXT NOT NULL DEFAULT '',
				parent_tool_call_id TEXT NOT NULL DEFAULT '',
				depth INTEGER NOT NULL DEFAULT 0,
				title TEXT NOT NULL,
				workspace_path TEXT NOT NULL DEFAULT '',
				agent_profile_slug TEXT NOT NULL DEFAULT 'main',
				model_id TEXT NOT NULL DEFAULT '',
				provider_id TEXT NOT NULL DEFAULT '',
				thinking_effort TEXT NOT NULL DEFAULT '',
				permission_mode TEXT NOT NULL DEFAULT 'interactive',
				acp_mode TEXT NOT NULL DEFAULT '',
				status TEXT NOT NULL DEFAULT 'idle',
				latest_context_tokens INTEGER NOT NULL DEFAULT 0,
				context_window_limit INTEGER NOT NULL DEFAULT 200000,
				created_at INTEGER NOT NULL,
				updated_at INTEGER NOT NULL,
				last_active_at INTEGER NOT NULL
			);
			INSERT INTO sessions (id, runner_id, title, workspace_path, created_at, updated_at, last_active_at)
			VALUES ('sess_legacy', 'run_1', 'Legacy Session', '/repos/nex', 1, 1, 1);`,
		},
		{
			file: "archive.db",
			sql: `CREATE TABLE sessions (
				id TEXT PRIMARY KEY,
				runner_id TEXT NOT NULL,
				parent_session_id TEXT NOT NULL DEFAULT '',
				parent_tool_call_id TEXT NOT NULL DEFAULT '',
				depth INTEGER NOT NULL DEFAULT 0,
				title TEXT NOT NULL,
				workspace_path TEXT NOT NULL DEFAULT '',
				agent_profile_slug TEXT NOT NULL DEFAULT 'main',
				model_id TEXT NOT NULL DEFAULT '',
				provider_id TEXT NOT NULL DEFAULT '',
				thinking_effort TEXT NOT NULL DEFAULT '',
				permission_mode TEXT NOT NULL DEFAULT 'interactive',
				acp_mode TEXT NOT NULL DEFAULT '',
				status TEXT NOT NULL DEFAULT 'archived',
				latest_context_tokens INTEGER NOT NULL DEFAULT 0,
				context_window_limit INTEGER NOT NULL DEFAULT 200000,
				created_at INTEGER NOT NULL,
				updated_at INTEGER NOT NULL,
				last_active_at INTEGER NOT NULL,
				archived_at INTEGER NOT NULL
			);`,
		},
	} {
		db, err := sql.Open("sqlite", filepath.Join(dir, pair.file))
		if err != nil {
			t.Fatalf("open legacy %s: %v", pair.file, err)
		}
		if _, err := db.Exec(pair.sql); err != nil {
			_ = db.Close()
			t.Fatalf("seed legacy %s: %v", pair.file, err)
		}
		_ = db.Close()
	}

	st, err := Open(dir)
	if err != nil {
		t.Fatalf("Open() failed on legacy db: %v", err)
	}
	defer st.Close()

	sess, err := st.GetSession(context.Background(), "sess_legacy")
	if err != nil || sess.ID != "sess_legacy" || sess.WorktreeID != "" || sess.ProjectPath != "" {
		t.Fatalf("unexpected migrated legacy session: %+v err=%v", sess, err)
	}
}

func TestWorktreeCRUDAndSessionBinding(t *testing.T) {
	st, err := Open(t.TempDir())
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer st.Close()
	ctx := context.Background()

	// Default preferences check
	prefs := DefaultUserPreferences()
	if !prefs.WorktreeEnabled || prefs.WorktreeDefaultBranchMode != "branch" || prefs.WorktreeDefaultBaseRefMode != "remote_head" || prefs.WorktreeBranchPrefix != "nex/" {
		t.Fatalf("unexpected default worktree prefs: %+v", prefs)
	}

	wt, err := st.UpsertWorktree(ctx, WorktreeRecord{
		ID:           "wt_abc12345",
		RunnerID:     "run_1",
		ProjectKey:   "git:github.com/nex-harness/nex",
		RepoRootPath: "/repos/nex",
		WorktreePath: "/home/u/.nex/worktrees/nex-12345678/wt_abc12345",
		Name:         "feat-auth",
		BranchMode:   "branch",
		BranchName:   "nex/feat-auth",
		BaseRef:      "origin/main",
		BaseCommit:   "deadbeef",
		Origin:       "user",
		Status:       "ready",
	})
	if err != nil {
		t.Fatalf("upsert worktree: %v", err)
	}
	if wt.ID != "wt_abc12345" || wt.KeepPolicy != "auto" {
		t.Fatalf("unexpected worktree: %+v", wt)
	}

	sess, err := st.CreateOrUpdateSession(ctx, SessionRecord{
		ID:            "sess_1",
		RunnerID:      "run_1",
		Title:         "Auth work",
		WorkspacePath: "/repos/nex",
		ProjectPath:   "/repos/nex",
	})
	if err != nil {
		t.Fatalf("create session: %v", err)
	}

	bound, err := st.BindSessionWorktree(ctx, sess.ID, wt.ID, wt.WorktreePath, wt.RepoRootPath)
	if err != nil {
		t.Fatalf("bind session worktree: %v", err)
	}
	if bound.WorktreeID != wt.ID || bound.WorkspacePath != wt.WorktreePath || bound.ProjectPath != wt.RepoRootPath {
		t.Fatalf("unexpected bound session: %+v", bound)
	}

	listed, err := st.ListWorktrees(ctx, WorktreeFilter{RunnerID: "run_1", RepoRootPath: "/repos/nex"})
	if err != nil || len(listed) != 1 || listed[0].SessionCount != 1 {
		t.Fatalf("expected 1 worktree with session_count=1, got %+v err=%v", listed, err)
	}

	// Archive and restore preserves worktree_id and project_path
	if err := st.ArchiveSession(ctx, sess.ID); err != nil {
		t.Fatalf("archive session: %v", err)
	}
	archived, err := st.ListArchivedSessions(ctx, 10, 0)
	if err != nil || len(archived) != 1 || archived[0].WorktreeID != wt.ID || archived[0].ProjectPath != wt.RepoRootPath {
		t.Fatalf("archived session lost worktree fields: %+v err=%v", archived, err)
	}
	if err := st.UnarchiveSession(ctx, sess.ID); err != nil {
		t.Fatalf("unarchive session: %v", err)
	}

	// Unbind sessions returns session back to project_path
	unbound, err := st.UnbindWorktreeSessions(ctx, wt.ID, wt.RepoRootPath)
	if err != nil || len(unbound) != 1 || unbound[0].WorktreeID != "" || unbound[0].WorkspacePath != wt.RepoRootPath {
		t.Fatalf("unexpected unbound sessions: %+v err=%v", unbound, err)
	}

	// Pinning & status update
	pinned := "pinned"
	name := "feat-auth-v2"
	updated, err := st.UpdateWorktreeMeta(ctx, wt.ID, &name, &pinned)
	if err != nil || updated.KeepPolicy != "pinned" || updated.Name != "feat-auth-v2" {
		t.Fatalf("update meta failed: %+v err=%v", updated, err)
	}

	if err := st.MarkWorktreeStatus(ctx, wt.ID, "removed"); err != nil {
		t.Fatalf("mark removed: %v", err)
	}
	afterRemove, err := st.ListWorktrees(ctx, WorktreeFilter{RunnerID: "run_1"})
	if err != nil || len(afterRemove) != 0 {
		t.Fatalf("expected 0 active worktrees, got %+v err=%v", afterRemove, err)
	}
}
