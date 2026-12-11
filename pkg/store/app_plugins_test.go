package store

import (
	"context"
	"encoding/json"
	"testing"
)

func TestAppPluginStoreCRUDAndSecrets(t *testing.T) {
	t.Parallel()
	st, err := Open(t.TempDir())
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer st.Close()

	ctx := context.Background()
	rec := AppPluginRecord{
		ID:           "telegram-notify",
		Name:         "Telegram Notify",
		Version:      "0.1.0",
		Description:  "Telegram channel",
		Runtime:      "js",
		SourceKind:   "dir",
		InstallDir:   "/tmp/plugins/telegram-notify",
		ManifestJSON: json.RawMessage(`{"id":"telegram-notify","provides":["notify.channel"]}`),
		Enabled:      true,
		Config:       map[string]any{"chat_id": "123456"},
	}
	if err := st.UpsertAppPlugin(ctx, rec, map[string]string{"bot_token": "tok-secret"}); err != nil {
		t.Fatalf("upsert app plugin: %v", err)
	}

	got, err := st.GetAppPlugin(ctx, "telegram-notify")
	if err != nil || got == nil {
		t.Fatalf("get plugin: got=%v err=%v", got, err)
	}
	if !got.HasSecrets["bot_token"] || got.Config["chat_id"] != "123456" {
		t.Fatalf("unexpected plugin record: %+v", got)
	}

	// Updating config without bot_token preserves stored encrypted secret.
	rec.Config["chat_id"] = "999999"
	if err := st.UpsertAppPlugin(ctx, rec, map[string]string{}); err != nil {
		t.Fatalf("update plugin: %v", err)
	}
	sec, err := st.DecryptAppPluginSecrets(ctx, "telegram-notify")
	if err != nil || sec["bot_token"] != "tok-secret" {
		t.Fatalf("expected preserved secret, got=%+v err=%v", sec, err)
	}

	// KV CRUD + cascade delete
	if err := st.SetAppPluginKV(ctx, "telegram-notify", "cursor", json.RawMessage(`{"offset":42}`)); err != nil {
		t.Fatalf("set kv: %v", err)
	}
	val, ok, err := st.GetAppPluginKV(ctx, "telegram-notify", "cursor")
	if err != nil || !ok || string(val) != `{"offset":42}` {
		t.Fatalf("get kv: ok=%v val=%s err=%v", ok, string(val), err)
	}

	if err := st.DeleteAppPlugin(ctx, "telegram-notify"); err != nil {
		t.Fatalf("delete plugin: %v", err)
	}
	allKV, _ := st.ListAppPluginKV(ctx, "telegram-notify")
	if len(allKV) != 0 {
		t.Fatalf("expected cascaded kv delete, got %+v", allKV)
	}
}
