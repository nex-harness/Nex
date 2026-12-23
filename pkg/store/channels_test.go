package store

import (
	"context"
	"testing"
)

func TestChannelInstancesAndBindingsCRUD(t *testing.T) {
	st, err := Open(t.TempDir())
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer st.Close()
	ctx := context.Background()

	inst := ChannelInstanceRecord{
		ID:       "ch_tg_1",
		PluginID: "nex-channel-telegram",
		Name:     "Dev Telegram Bot",
		Enabled:  true,
		Config:   map[string]any{"api_base_url": "https://api.telegram.org"},
		Policy: ChannelInstancePolicy{
			AllowedRunners:        []string{"runner-1"},
			MaxPermissionMode:     "plan",
			DefaultPermissionMode: "full_access", // should clamp to max ("plan")
			ReplyMode:             "streaming",
		},
	}
	if err := st.UpsertChannelInstance(ctx, inst, map[string]string{"bot_token": "123:secret"}); err != nil {
		t.Fatalf("upsert instance: %v", err)
	}

	got, err := st.GetChannelInstance(ctx, "ch_tg_1")
	if err != nil || got == nil {
		t.Fatalf("get instance: %v", err)
	}
	if !got.HasSecrets["bot_token"] {
		t.Fatalf("expected bot_token in HasSecrets")
	}
	if got.Policy.DefaultPermissionMode != "plan" {
		t.Fatalf("expected DefaultPermissionMode clamped to plan, got %q", got.Policy.DefaultPermissionMode)
	}
	secs, err := st.DecryptChannelInstanceSecrets(ctx, "ch_tg_1")
	if err != nil {
		t.Fatalf("decrypt secrets: %v", err)
	}
	if secs["bot_token"] != "123:secret" {
		t.Fatalf("unexpected secret: %q", secs["bot_token"])
	}

	// Update config without overwriting secrets
	got.Name = "Dev Telegram Bot v2"
	if err := st.UpsertChannelInstance(ctx, *got, nil); err != nil {
		t.Fatalf("update instance: %v", err)
	}
	secs2, _ := st.DecryptChannelInstanceSecrets(ctx, "ch_tg_1")
	if secs2["bot_token"] != "123:secret" {
		t.Fatalf("secret should be preserved when newSecrets is nil")
	}

	// Transport state & status updates
	if err := st.UpdateChannelInstanceTransportState(ctx, "ch_tg_1", map[string]any{"poll_cursor": float64(42)}); err != nil {
		t.Fatalf("update transport state: %v", err)
	}
	if err := st.UpdateChannelInstanceStatus(ctx, "ch_tg_1", "polling", "", 1700000000); err != nil {
		t.Fatalf("update status: %v", err)
	}
	got2, _ := st.GetChannelInstance(ctx, "ch_tg_1")
	if got2.LastStatus != "polling" || got2.TransportState["poll_cursor"] != float64(42) {
		t.Fatalf("unexpected updated instance: %+v", got2)
	}

	// Bindings CRUD
	b := ChannelBindingRecord{
		ID:              "bind_1",
		InstanceID:      "ch_tg_1",
		ChatKey:         "dm:999",
		ChatType:        "private",
		ChatID:          "999",
		ProviderUserID:  "999",
		DisplayName:     "alice",
		ActiveSessionID: "sess_abc",
		RunnerID:        "runner-1",
		ReplyMode:       "streaming",
	}
	if err := st.UpsertChannelBinding(ctx, b); err != nil {
		t.Fatalf("upsert binding: %v", err)
	}
	gotB, err := st.GetChannelBindingByChatKey(ctx, "ch_tg_1", "dm:999")
	if err != nil || gotB == nil || gotB.ActiveSessionID != "sess_abc" {
		t.Fatalf("get binding: %+v, err=%v", gotB, err)
	}
	bySess, err := st.ListChannelBindingsBySession(ctx, "sess_abc")
	if err != nil || len(bySess) != 1 {
		t.Fatalf("list by session: %+v, err=%v", bySess, err)
	}

	// Delete instance cascades bindings
	if err := st.DeleteChannelInstance(ctx, "ch_tg_1"); err != nil {
		t.Fatalf("delete instance: %v", err)
	}
	leftBindings, err := st.ListChannelBindings(ctx, "ch_tg_1")
	if err != nil || len(leftBindings) != 0 {
		t.Fatalf("expected bindings cascaded on delete, got %d", len(leftBindings))
	}
}
