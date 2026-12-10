package store

import (
	"context"
	"database/sql"
	"errors"
	"testing"
)

func TestRunnerDelegationAndPreserveOnReconnect(t *testing.T) {
	ctx := context.Background()
	st, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	// 1. New runner defaults delegation_policy to "allow" and preserves empty description
	if err := st.UpsertRunner(ctx, RunnerRecord{
		ID:     "run_gpu",
		Name:   "Linux GPU",
		OS:     "linux",
		Arch:   "amd64",
		Tags:   []string{"gpu"},
		Status: "online",
	}); err != nil {
		t.Fatal(err)
	}

	got, err := st.GetRunner(ctx, "run_gpu")
	if err != nil {
		t.Fatal(err)
	}
	if got.DelegationPolicy != "allow" {
		t.Fatalf("expected default delegation_policy 'allow', got %q", got.DelegationPolicy)
	}
	if got.Description != "" {
		t.Fatalf("expected empty description, got %q", got.Description)
	}

	// 2. Reject invalid delegation_policy
	badPol := "superuser"
	if err := st.UpdateRunnerDelegation(ctx, "run_gpu", nil, nil, &badPol); err == nil {
		t.Fatal("expected invalid delegation_policy to return error")
	}

	// 3. Update description, tags, and delegation_policy
	desc := "RTX4090 build node"
	tags := []string{"gpu", "cuda", "gpu"} // deduplicated
	pol := "read_only"
	if err := st.UpdateRunnerDelegation(ctx, "run_gpu", &desc, &tags, &pol); err != nil {
		t.Fatal(err)
	}

	got, err = st.GetRunner(ctx, "run_gpu")
	if err != nil {
		t.Fatal(err)
	}
	if got.Description != desc || got.DelegationPolicy != "read_only" {
		t.Fatalf("unexpected updated fields: %+v", got)
	}
	if len(got.Tags) != 2 || got.Tags[0] != "gpu" || got.Tags[1] != "cuda" {
		t.Fatalf("expected deduplicated tags [gpu cuda], got %+v", got.Tags)
	}

	// 4. Reconnect UpsertRunner must NOT overwrite user-edited description, delegation_policy, or tags
	if err := st.UpsertRunner(ctx, RunnerRecord{
		ID:               "run_gpu",
		Name:             "Linux GPU",
		OS:               "linux",
		Arch:             "amd64",
		Tags:             []string{"cli-default"},
		Description:      "should-not-overwrite",
		DelegationPolicy: "allow",
		Status:           "online",
	}); err != nil {
		t.Fatal(err)
	}

	afterHello, err := st.GetRunner(ctx, "run_gpu")
	if err != nil {
		t.Fatal(err)
	}
	if afterHello.Description != desc || afterHello.DelegationPolicy != "read_only" || len(afterHello.Tags) != 2 {
		t.Fatalf("expected user-edited fields preserved across reconnect, got %+v", afterHello)
	}

	// 5. Missing runner returns sql.ErrNoRows
	if err := st.UpdateRunnerDelegation(ctx, "run_missing", &desc, nil, nil); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("expected sql.ErrNoRows for missing runner, got %v", err)
	}

	// 6. ListChildSessions returns only children of parent
	_, _ = st.CreateOrUpdateSession(ctx, SessionRecord{ID: "sess_p", RunnerID: "run_gpu", Title: "Parent"})
	_, _ = st.CreateOrUpdateSession(ctx, SessionRecord{ID: "sess_c1", RunnerID: "run_gpu", ParentSessionID: "sess_p", Depth: 1, Title: "C1"})
	_, _ = st.CreateOrUpdateSession(ctx, SessionRecord{ID: "sess_c2", RunnerID: "run_other", ParentSessionID: "sess_p", Depth: 1, Title: "C2"})
	_, _ = st.CreateOrUpdateSession(ctx, SessionRecord{ID: "sess_other", RunnerID: "run_gpu", ParentSessionID: "sess_x", Depth: 1, Title: "Other"})

	children, err := st.ListChildSessions(ctx, "sess_p")
	if err != nil {
		t.Fatal(err)
	}
	if len(children) != 2 || children[0].ID != "sess_c1" || children[1].ID != "sess_c2" {
		t.Fatalf("unexpected ListChildSessions output: %+v", children)
	}
}
