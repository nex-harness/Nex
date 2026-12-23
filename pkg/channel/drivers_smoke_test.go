package channel

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/nex-harness/nex/pkg/appplugin"
	"github.com/nex-harness/nex/pkg/store"
)

func findSiblingPluginDir(pluginID string) string {
	candidates := []string{
		filepath.Join("..", "..", "..", "nex-plugins", "plugins", pluginID),
		filepath.Join("..", "..", "..", "nex-plugins-wt-channels", "plugins", pluginID),
	}
	for _, c := range candidates {
		abs, err := filepath.Abs(c)
		if err != nil {
			continue
		}
		if _, err := os.Stat(filepath.Join(abs, "manifest.json")); err == nil {
			return abs
		}
	}
	return ""
}

func TestRealTelegramAndDiscordPluginsEndToEnd(t *testing.T) {
	tgDir := findSiblingPluginDir("nex-channel-telegram")
	dcDir := findSiblingPluginDir("nex-channel-discord")
	if tgDir == "" || dcDir == "" {
		t.Skip("sibling nex-plugins checkout with channel drivers not present")
	}

	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer st.Close()
	ctx := context.Background()

	var mu sync.Mutex
	var tgSent []string
	var dcSent []string
	tgPollCount := 0

	// Mock Telegram + Discord API & Gateway server
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		// Telegram endpoints
		case strings.HasSuffix(r.URL.Path, "/getMe"):
			_ = json.NewEncoder(w).Encode(map[string]any{
				"ok": true, "result": map[string]any{"id": 1001, "username": "nex_dev_bot", "first_name": "Nex Dev"},
			})
		case strings.HasSuffix(r.URL.Path, "/deleteWebhook"), strings.HasSuffix(r.URL.Path, "/setMyCommands"):
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "result": true})
		case strings.HasSuffix(r.URL.Path, "/getUpdates"):
			mu.Lock()
			tgPollCount++
			n := tgPollCount
			mu.Unlock()
			if n == 1 {
				_ = json.NewEncoder(w).Encode(map[string]any{
					"ok": true,
					"result": []map[string]any{{
						"update_id": 555,
						"message": map[string]any{
							"message_id": 10,
							"chat":       map[string]any{"id": 777, "type": "private"},
							"from":       map[string]any{"id": 777, "username": "alice"},
							"text":       "hello telegram",
						},
					}},
				})
				return
			}
			time.Sleep(50 * time.Millisecond)
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "result": []any{}})
		case strings.HasSuffix(r.URL.Path, "/sendMessage"):
			var body struct {
				Text string `json:"text"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			mu.Lock()
			tgSent = append(tgSent, body.Text)
			mu.Unlock()
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "result": map[string]any{"message_id": 99}})

		// Discord endpoints
		case r.URL.Path == "/discord/users/@me":
			_ = json.NewEncoder(w).Encode(map[string]any{"id": "2002", "username": "nex_discord"})
		case r.URL.Path == "/discord/gateway/bot":
			wsURL := "ws" + strings.TrimPrefix(srv.URL, "http") + "/discord-ws"
			_ = json.NewEncoder(w).Encode(map[string]any{"url": wsURL})
		case r.URL.Path == "/discord-ws":
			ws, err := websocket.Accept(w, r, &websocket.AcceptOptions{InsecureSkipVerify: true})
			if err != nil {
				return
			}
			defer ws.Close(websocket.StatusNormalClosure, "bye")
			// Send Gateway HELLO (op 10)
			_ = ws.Write(r.Context(), websocket.MessageText, []byte(`{"op":10,"d":{"heartbeat_interval":5000}}`))
			// Expect IDENTIFY (op 2)
			_, idFrame, err := ws.Read(r.Context())
			if err != nil || !strings.Contains(string(idFrame), `"op":2`) {
				return
			}
			// Send READY + DM MESSAGE_CREATE
			_ = ws.Write(r.Context(), websocket.MessageText, []byte(`{"op":0,"s":1,"t":"READY","d":{"session_id":"dc_sess_1","user":{"id":"2002","username":"nex_discord"}}}`))
			_ = ws.Write(r.Context(), websocket.MessageText, []byte(`{"op":0,"s":2,"t":"MESSAGE_CREATE","d":{"id":"msg_1","channel_id":"dm_ch_1","content":"hello discord","author":{"id":"u_dc","username":"bob","bot":false}}}`))
			for {
				if _, _, err := ws.Read(r.Context()); err != nil {
					return
				}
			}
		case strings.HasPrefix(r.URL.Path, "/discord/channels/") && strings.HasSuffix(r.URL.Path, "/messages"):
			var body struct {
				Content string `json:"content"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			mu.Lock()
			dcSent = append(dcSent, body.Content)
			mu.Unlock()
			_ = json.NewEncoder(w).Encode(map[string]any{"id": "dc_reply_1"})
		}
	}))
	defer srv.Close()

	pluginHost := appplugin.NewHost(st, srv.Client())
	if _, err := pluginHost.InstallFromDir(ctx, tgDir); err != nil {
		t.Fatalf("install real telegram plugin: %v", err)
	}
	if _, err := pluginHost.InstallFromDir(ctx, dcDir); err != nil {
		t.Fatalf("install real discord plugin: %v", err)
	}

	bridge := newMockBridge()
	hub := NewHub(st, pluginHost, bridge, srv.Client())
	defer hub.Close()

	_ = st.UpsertChannelInstance(ctx, store.ChannelInstanceRecord{
		ID: "real_tg", PluginID: "nex-channel-telegram", Name: "Real TG", Enabled: true,
		Config: map[string]any{"transport": "http_poll", "api_base_url": srv.URL},
	}, map[string]string{"bot_token": "tg_token_123"})

	_ = st.UpsertChannelInstance(ctx, store.ChannelInstanceRecord{
		ID: "real_dc", PluginID: "nex-channel-discord", Name: "Real Discord", Enabled: true,
		Config: map[string]any{"transport": "websocket", "api_base_url": srv.URL + "/discord"},
	}, map[string]string{"bot_token": "dc_token_456"})

	// Probe both real plugins
	tgProbe, err := hub.TestInstance(ctx, "real_tg")
	if err != nil || !tgProbe.OK || tgProbe.Username != "nex_dev_bot" {
		t.Fatalf("real telegram probe failed: res=%+v err=%v", tgProbe, err)
	}
	dcProbe, err := hub.TestInstance(ctx, "real_dc")
	if err != nil || !dcProbe.OK || dcProbe.Username != "nex_discord" {
		t.Fatalf("real discord probe failed: res=%+v err=%v", dcProbe, err)
	}

	if err := hub.Start(ctx); err != nil {
		t.Fatalf("hub start: %v", err)
	}

	deadline := time.Now().Add(4 * time.Second)
	for time.Now().Before(deadline) {
		mu.Lock()
		done := len(tgSent) > 0 && len(dcSent) > 0
		mu.Unlock()
		if done {
			break
		}
		time.Sleep(40 * time.Millisecond)
	}

	mu.Lock()
	defer mu.Unlock()
	if len(tgSent) == 0 || !strings.Contains(tgSent[0], "/bind") {
		t.Fatalf("expected real telegram plugin to reply with bind guidance, got %+v", tgSent)
	}
	if len(dcSent) == 0 || !strings.Contains(dcSent[0], "/bind") {
		t.Fatalf("expected real discord plugin to reply with bind guidance, got %+v", dcSent)
	}
}
