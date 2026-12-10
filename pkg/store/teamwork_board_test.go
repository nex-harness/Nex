package store

import (
	"context"
	"database/sql"
	"errors"
	"testing"
)

func TestTeamworkTaskBoardMailboxAndDetach(t *testing.T) {
	ctx := context.Background()
	st, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	// 1. Task Board CRUD
	t1, err := st.CreateTeamTask(ctx, TeamTaskRecord{
		RootSessionID: "sess_root_tw",
		Title:         "Build macOS bundle",
		Description:   "Run darwin arm64 tests",
	})
	if err != nil {
		t.Fatal(err)
	}
	if t1.Status != "pending" {
		t.Fatalf("expected initial status 'pending', got %q", t1.Status)
	}

	t2, err := st.CreateTeamTask(ctx, TeamTaskRecord{
		RootSessionID: "sess_root_tw",
		Title:         "Aggregate release artifacts",
		DependsOn:     []string{t1.ID},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(t2.DependsOn) != 1 || t2.DependsOn[0] != t1.ID {
		t.Fatalf("expected DependsOn=[%s], got %+v", t1.ID, t2.DependsOn)
	}

	inProg := "in_progress"
	runnerID := "run_mac"
	childID := "sess_child_mac"
	done := "completed"
	sum := "dmg built & tests green"
	if _, err := st.UpdateTeamTask(ctx, t1.ID, &inProg, &runnerID, &childID, nil); err != nil {
		t.Fatal(err)
	}
	updated, err := st.UpdateTeamTask(ctx, t1.ID, &done, nil, nil, &sum)
	if err != nil {
		t.Fatal(err)
	}
	if updated.Status != "completed" || updated.AssigneeRunnerID != runnerID || updated.ResultSummary != sum {
		t.Fatalf("unexpected updated task: %+v", updated)
	}

	tasks, err := st.ListTeamTasks(ctx, "sess_root_tw")
	if err != nil || len(tasks) != 2 {
		t.Fatalf("expected 2 tasks, got len=%d err=%v", len(tasks), err)
	}

	// 2. Peer Mailbox
	m1, err := st.SendTeamMail(ctx, TeamMailRecord{
		RootSessionID: "sess_root_tw",
		FromSessionID: childID,
		FromRunnerID:  runnerID,
		ToRole:        "coordinator",
		Subject:       "Build done",
		Body:          "DMG verified",
	})
	if err != nil {
		t.Fatal(err)
	}
	unread, err := st.ListTeamMail(ctx, "sess_root_tw", "", "coordinator", true)
	if err != nil || len(unread) != 1 {
		t.Fatalf("expected 1 unread mail, got %d err=%v", len(unread), err)
	}
	if err := st.MarkTeamMailRead(ctx, m1.ID); err != nil {
		t.Fatal(err)
	}
	unreadAfter, err := st.ListTeamMail(ctx, "sess_root_tw", "", "coordinator", true)
	if err != nil || len(unreadAfter) != 0 {
		t.Fatalf("expected 0 unread mail after mark_read, got %d err=%v", len(unreadAfter), err)
	}

	// 3. Detach child session into standalone root session
	_, _ = st.CreateOrUpdateSession(ctx, SessionRecord{ID: "sess_root_tw", RunnerID: "run_a", Depth: 0, Title: "Root"})
	_, _ = st.CreateOrUpdateSession(ctx, SessionRecord{ID: "sess_plain", RunnerID: "run_a", Depth: 0, Title: "Plain"})
	_, _ = st.CreateOrUpdateSession(ctx, SessionRecord{ID: childID, RunnerID: runnerID, ParentSessionID: "sess_root_tw", ParentToolCallID: "tc_1", Depth: 1, Title: "Worker"})

	listed, err := st.ListSessions(ctx, "", false)
	if err != nil {
		t.Fatal(err)
	}
	var twFlag, plainFlag bool
	for _, s := range listed {
		if s.ID == "sess_root_tw" {
			twFlag = s.HasTeamwork
		}
		if s.ID == "sess_plain" {
			plainFlag = s.HasTeamwork
		}
	}
	if !twFlag || plainFlag {
		t.Fatalf("expected HasTeamwork=true for sess_root_tw (%v) and false for sess_plain (%v)", twFlag, plainFlag)
	}

	detached, err := st.DetachSession(ctx, childID)
	if err != nil {
		t.Fatal(err)
	}
	if detached.ParentSessionID != "" || detached.ParentToolCallID != "" || detached.Depth != 0 {
		t.Fatalf("expected detached top-level session, got %+v", detached)
	}
	if _, err := st.DetachSession(ctx, "sess_nonexistent"); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("expected sql.ErrNoRows for missing session, got %v", err)
	}
}
